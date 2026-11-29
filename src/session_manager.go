package src

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

// SESSION_SHUTDOWN_WAIT bounds how long Shutdown waits for the sessions it
// ends to be removed, registry files included.
const SESSION_SHUTDOWN_WAIT = 3 * time.Second

// The session manager is the server's in-memory table of live sessions.
// Each one normally runs in its own session host process, reached through a
// RemoteSession over the connection SpawnSessionHost returns. It knows
// which client (WebSocket) each session is attached to, so a new attach can
// take the session over and tell the client it displaced.

var (
	// ErrSessionNotFound is returned for an id that names no live session.
	ErrSessionNotFound = errors.New("session not found")
	// ErrNicknameTaken is returned for a nickname another running session
	// already has.
	ErrNicknameTaken = errors.New("nickname is already used by a running session")
	// ErrSessionManagerClosed is returned by Create after Shutdown.
	ErrSessionManagerClosed = errors.New("session manager is shut down")
)

// SessionManagerOptions configures NewSessionManager. The server sets
// RegistryDir and CommandSleep and leaves the rest zero.
type SessionManagerOptions struct {
	// RegistryDir is where each session's registry file goes
	// (session_registry.go); "" keeps no registry, as in most tests.
	RegistryDir string
	// Dial connects to a recorded host for the startup scan; nil means
	// DialRemoteSession with SESSION_SCAN_HELLO_TIMEOUT.
	Dial func(socket string) (*RemoteSession, HelloReplyMsg, error)
	// HostProcess checks a recorded pid; nil means checkHostProcess.
	HostProcess func(pid int, id string) hostProcessState
	// PollInterval overrides UNREACHABLE_SESSION_POLL_INTERVAL.
	PollInterval time.Duration
	// Spawn starts a host; nil means SpawnSessionHost with default
	// options. Tests replace it to run hosts in-process.
	Spawn func(SessionHostSpec) (*SpawnedHost, error)
	// SocketPath returns a new session's socket path; nil means the
	// default placement (SessionSocketPath).
	SocketPath func(id string) (string, error)
	// CommandSleep is passed to an in-process fallback session.
	CommandSleep func(time.Duration)
}

// SessionManager tracks the server's live sessions. Its mutex guards only
// the map and each entry's fields and is never held across I/O.
type SessionManager struct {
	opts SessionManagerOptions

	mu       sync.Mutex
	sessions map[string]*managedSession
	closed   bool
	onChange func()

	// changed wakes the goroutine OnChange starts. It holds at most one
	// pending wake-up, so a burst of changes runs onChange once or twice,
	// never once per change, and the last run sees the final state.
	changed    chan struct{}
	changeOnce sync.Once
}

// managedSession is one entry. attachMu serializes attaches and detaches,
// so the session's output target and clientID change together.
type managedSession struct {
	sess     Session
	attachMu sync.Mutex
	// token is a persistent session's own token ("" for quick), and
	// hasRecord whether it has a registry file. Both are set before the
	// entry is added and never change.
	token     string
	hasRecord bool
	// removed is closed once watch has removed the entry and cleaned up.
	removed chan struct{}

	// Guarded by SessionManager.mu.
	info       SessionInfo
	onTakeover func()
}

// SessionInfo describes a live session.
type SessionInfo struct {
	ID       string
	Mode     SessionMode
	Nickname string
	Profile  string
	// ClientID is the attached client, or "".
	ClientID string
	// InProcess is set for a quick session that runs in the server
	// because its host couldn't be spawned.
	InProcess bool
	// Socket and PID locate the session's host.
	Socket    string
	PID       int
	CreatedAt time.Time
	// Cols and Rows are the pty's size, as last set through the manager.
	Cols, Rows uint16
	// State is attached or detached, or for a session whose host can only
	// be killed, not-responding or needs-old-version.
	State SessionState
}

// NewSessionOptions describes a session for Create.
type NewSessionOptions struct {
	Mode        SessionMode
	Nickname    string
	ProfileName string
	Profile     Profile
	Cols, Rows  uint16
}

// NewSessionManager returns an empty manager.
func NewSessionManager(opts SessionManagerOptions) *SessionManager {
	if opts.Spawn == nil {
		opts.Spawn = func(spec SessionHostSpec) (*SpawnedHost, error) {
			return SpawnSessionHost(spec, SessionHostSpawnOptions{})
		}
	}
	if opts.Dial == nil {
		opts.Dial = func(socket string) (*RemoteSession, HelloReplyMsg, error) {
			return dialRemoteSession(socket, SESSION_SCAN_HELLO_TIMEOUT)
		}
	}
	if opts.HostProcess == nil {
		opts.HostProcess = checkHostProcess
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = UNREACHABLE_SESSION_POLL_INTERVAL
	}
	return &SessionManager{opts: opts, sessions: make(map[string]*managedSession), changed: make(chan struct{}, 1)}
}

// OnChange sets f to run whenever the session list changes: a session is
// created, adopted, renamed, attached, detached or removed. f runs on its
// own goroutine, never under the manager's locks, so it may call List.
func (m *SessionManager) OnChange(f func()) {
	m.mu.Lock()
	m.onChange = f
	m.mu.Unlock()
	m.changeOnce.Do(func() {
		go func() {
			for range m.changed {
				m.mu.Lock()
				f := m.onChange
				m.mu.Unlock()
				if f != nil {
					f()
				}
			}
		}()
	})
}

// notify schedules a run of the OnChange function without blocking.
func (m *SessionManager) notify() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

// Create starts a session in a new host and writes its registry file. If a
// quick session's host can't be spawned, it runs in-process instead, with
// no registry file, so the terminal still opens; a persistent session
// can't outlive the server in-process, so its spawn failure is returned,
// as is a failure to write its registry file, without which no later
// server could find it.
func (m *SessionManager) Create(o NewSessionOptions) (SessionInfo, Session, error) {
	id, err := m.reserve(o.Nickname)
	if err != nil {
		return SessionInfo{}, nil, err
	}
	info := SessionInfo{ID: id, Mode: o.Mode, Nickname: o.Nickname, Profile: o.ProfileName, Cols: o.Cols, Rows: o.Rows}

	sess, err := m.spawn(id, o, &info)
	if err != nil {
		if o.Mode != SessionQuick {
			return SessionInfo{}, nil, err
		}
		Warnf("session host failed to start, running the session in the server: %v", err)
		local, lerr := newLocalSession(SessionOptions{
			ID:           id,
			Mode:         o.Mode,
			Profile:      o.Profile,
			Cols:         o.Cols,
			Rows:         o.Rows,
			CommandSleep: m.opts.CommandSleep,
		})
		if lerr != nil {
			return SessionInfo{}, nil, lerr
		}
		sess = local
		info.InProcess = true
		info.CreatedAt = time.Now()
	}
	ms := &managedSession{sess: sess, info: info, removed: make(chan struct{})}
	abandon := func(err error) (SessionInfo, Session, error) {
		_ = sess.Kill()
		if rs, ok := sess.(*RemoteSession); ok {
			_ = rs.Close()
		}
		if ms.hasRecord {
			m.removeRecord(id)
		}
		return SessionInfo{}, nil, err
	}

	if o.Mode == SessionPersistent {
		if ms.token, err = generateToken(TOKEN_LENGTH); err != nil {
			return abandon(fmt.Errorf("session token: %w", err))
		}
	}
	if m.opts.RegistryDir != "" && !info.InProcess {
		if err := writeSessionRecord(m.opts.RegistryDir, newSessionRecord(info, ms.token)); err != nil {
			if o.Mode == SessionPersistent {
				return abandon(err)
			}
			Warnf("session %s: %v", id, err)
		} else {
			ms.hasRecord = true
		}
	}

	m.mu.Lock()
	if err := m.checkAddLocked(id, o.Nickname); err != nil {
		m.mu.Unlock()
		return abandon(err)
	}
	m.sessions[id] = ms
	m.mu.Unlock()

	go m.watch(id, ms)
	m.notify()
	return withState(info), sess, nil
}

// adopt adds a session that is already running, found by the startup
// scan, with its registry file in place. A nickname another session
// already has is cleared, since nicknames must be unique.
func (m *SessionManager) adopt(sess Session, info SessionInfo, token string) error {
	ms := &managedSession{sess: sess, token: token, hasRecord: true, removed: make(chan struct{})}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrSessionManagerClosed
	}
	if _, dup := m.sessions[info.ID]; dup {
		m.mu.Unlock()
		return fmt.Errorf("session %s is already in the list", info.ID)
	}
	clash := m.checkAddLocked(info.ID, info.Nickname) != nil
	if clash {
		Warnf("session %s: clearing nickname %q, which another session already has", info.ID, info.Nickname)
		info.Nickname = ""
	}
	ms.info = info
	m.sessions[info.ID] = ms
	m.mu.Unlock()
	if rs, ok := sess.(*RemoteSession); ok && clash {
		_ = rs.Rename("")
	}
	go m.watch(info.ID, ms)
	m.notify()
	return nil
}

// removeRecord deletes session id's registry file, if there is a registry.
func (m *SessionManager) removeRecord(id string) {
	if m.opts.RegistryDir == "" {
		return
	}
	if err := removeSessionRecord(m.opts.RegistryDir, id); err != nil {
		Warnf("session %s: remove registry file: %v", id, err)
	}
}

// withState fills in info.State from its client, unless it is a kill-only
// state.
func withState(info SessionInfo) SessionInfo {
	if info.State == sessionStateNone || info.State == SessionAttached || info.State == SessionDetached {
		info.State = SessionDetached
		if info.ClientID != "" {
			info.State = SessionAttached
		}
	}
	return info
}

// reserve checks that the manager is open and nickname is free, and
// returns a new id no live session has. The nickname is checked again when
// the session is added, since the spawn runs unlocked.
func (m *SessionManager) reserve(nickname string) (string, error) {
	for {
		id, err := newSessionID()
		if err != nil {
			return "", fmt.Errorf("session id: %w", err)
		}
		m.mu.Lock()
		err = m.checkAddLocked(id, nickname)
		_, clash := m.sessions[id]
		m.mu.Unlock()
		if err != nil {
			return "", err
		}
		if !clash {
			return id, nil
		}
	}
}

func (m *SessionManager) checkAddLocked(id, nickname string) error {
	if m.closed {
		return ErrSessionManagerClosed
	}
	if nickname == "" {
		return nil
	}
	for other, ms := range m.sessions {
		if other != id && ms.info.Nickname == nickname {
			return fmt.Errorf("%w: %q", ErrNicknameTaken, nickname)
		}
	}
	return nil
}

func (m *SessionManager) spawn(id string, o NewSessionOptions, info *SessionInfo) (Session, error) {
	spec := SessionHostSpec{
		ID:          id,
		Mode:        o.Mode,
		Nickname:    o.Nickname,
		ProfileName: o.ProfileName,
		Profile:     o.Profile,
		Cols:        o.Cols,
		Rows:        o.Rows,
	}
	if m.opts.SocketPath != nil {
		var err error
		if spec.Socket, err = m.opts.SocketPath(id); err != nil {
			return nil, err
		}
	}
	host, err := m.opts.Spawn(spec)
	if err != nil {
		return nil, err
	}
	info.Socket = host.Socket
	info.PID = host.PID
	info.CreatedAt = host.Hello.CreatedAt
	return newRemoteSession(host.Conn, host.Hello), nil
}

// watch removes the session once it ends: its shell exited, it was
// killed, or the connection to its host dropped. A session that ended is
// logged and its registry file deleted. A persistent session whose
// connection merely dropped keeps its file, since its host may still be
// running and the next server start can find it.
func (m *SessionManager) watch(id string, ms *managedSession) {
	defer close(ms.removed)
	sess := ms.sess
	<-sess.Done()
	m.mu.Lock()
	if cur, ok := m.sessions[id]; ok && cur == ms {
		delete(m.sessions, id)
	}
	info := ms.info
	closed := m.closed
	m.mu.Unlock()
	defer m.notify()

	ended := true
	dropped := false
	if rs, ok := sess.(*RemoteSession); ok {
		ended = rs.gotExited()
		dropped = !ended && !rs.wasClosed()
	}
	switch {
	case ended:
		code := fmt.Sprint(sess.ExitCode())
		if _, ok := sess.(*unreachableSession); ok {
			// Signalled by pid, or gone on its own: no one got its code.
			code = "unknown"
			removeStaleSocket(info.Socket)
		}
		Infof("session %s %q (%s) ended with exit code %s at %s",
			id, info.Nickname, info.Mode, code, time.Now().Format(time.RFC3339))
	case info.Mode == SessionQuick:
		// A quick host ends when its owner connection does.
		Debugf("session %s: quick session closed", id)
	case dropped && !closed:
		// The connection broke but the host may still be running: dial it
		// again, or list it as kill-only, so it never goes unlisted.
		m.reconnect(info, ms.token)
		return
	default:
		Debugf("session %s: disconnected from its host; keeping its registry file", id)
		return
	}
	if ms.hasRecord {
		m.removeRecord(id)
	}
}

func (m *SessionManager) get(id string) (*managedSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	}
	return ms, nil
}

// Get returns a live session and its description.
func (m *SessionManager) Get(id string) (Session, SessionInfo, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok {
		return nil, SessionInfo{}, false
	}
	return ms.sess, withState(ms.info), true
}

// SessionToken returns persistent session id's own token, which its URL
// carries. Quick sessions have none.
func (m *SessionManager) SessionToken(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok || ms.token == "" {
		return "", false
	}
	return ms.token, true
}

// ValidSessionToken reports whether token is session id's own token,
// compared in constant time like the run token (validateToken). An empty
// token is never valid.
func (m *SessionManager) ValidSessionToken(id, token string) bool {
	want, ok := m.SessionToken(id)
	return ok && token != "" && validateToken(token, want)
}

// AnyValidSessionToken reports whether token is some live persistent
// session's own token, comparing it with every one in constant time.
func (m *SessionManager) AnyValidSessionToken(token string) bool {
	if token == "" {
		return false
	}
	m.mu.Lock()
	tokens := make([]string, 0, len(m.sessions))
	for _, ms := range m.sessions {
		if ms.token != "" {
			tokens = append(tokens, ms.token)
		}
	}
	m.mu.Unlock()
	found := false
	for _, want := range tokens {
		if validateToken(token, want) {
			found = true
		}
	}
	return found
}

// Resolve returns the id of the live session that name names: a session
// id, or else a session's nickname.
func (m *SessionManager) Resolve(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[name]; ok {
		return name, true
	}
	for id, ms := range m.sessions {
		if ms.info.Nickname == name {
			return id, true
		}
	}
	return "", false
}

// Resize resizes session id's pty and records its new size.
func (m *SessionManager) Resize(id string, cols, rows uint16) error {
	ms, err := m.get(id)
	if err != nil {
		return err
	}
	if err := ms.sess.Resize(cols, rows); err != nil {
		return err
	}
	m.mu.Lock()
	ms.info.Cols, ms.info.Rows = cols, rows
	m.mu.Unlock()
	return nil
}

// List describes every live session, oldest first.
func (m *SessionManager) List() []SessionInfo {
	m.mu.Lock()
	list := make([]SessionInfo, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, withState(ms.info))
	}
	m.mu.Unlock()
	sort.Slice(list, func(i, j int) bool {
		if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
			return list[i].CreatedAt.Before(list[j].CreatedAt)
		}
		return list[i].ID < list[j].ID
	})
	return list
}

// Attach attaches client clientID to session id with output target w and
// returns the replay, as Session.Attach. A client already attached under
// another id is taken over: it stops receiving output and its onTakeover
// is called, so it can close its WebSocket. onTakeover may be nil.
func (m *SessionManager) Attach(id, clientID string, w io.Writer, onTakeover func()) ([]byte, error) {
	replay, _, err := m.AttachScreen(id, clientID, w, onTakeover)
	return replay, err
}

// AttachScreen is Attach that also reports whether the replay left the
// alternate screen on, for sessions that know (false for the rest).
func (m *SessionManager) AttachScreen(id, clientID string, w io.Writer, onTakeover func()) (replay []byte, altScreen bool, err error) {
	ms, err := m.get(id)
	if err != nil {
		return nil, false, err
	}
	ms.attachMu.Lock()
	defer ms.attachMu.Unlock()
	if sa, ok := ms.sess.(screenAttacher); ok {
		replay, altScreen, err = sa.AttachScreen(w)
	} else {
		replay, err = ms.sess.Attach(w)
	}
	if err != nil {
		return nil, false, err
	}
	m.mu.Lock()
	prev, takenOver := ms.info.ClientID, ms.onTakeover
	ms.info.ClientID, ms.onTakeover = clientID, onTakeover
	m.mu.Unlock()
	if prev != "" && prev != clientID && takenOver != nil {
		takenOver()
	}
	m.notify()
	return replay, altScreen, nil
}

// Detach detaches clientID from session id if it is still the attached
// client; a client that was taken over detaches nothing.
func (m *SessionManager) Detach(id, clientID string) {
	ms, err := m.get(id)
	if err != nil {
		return
	}
	ms.attachMu.Lock()
	defer ms.attachMu.Unlock()
	m.mu.Lock()
	ours := ms.info.ClientID == clientID
	if ours {
		ms.info.ClientID, ms.onTakeover = "", nil
	}
	m.mu.Unlock()
	if ours {
		ms.sess.Detach()
		m.notify()
	}
}

// Rename sets session id's nickname, which must be unique among running
// sessions ("" clears it).
func (m *SessionManager) Rename(id, nickname string) error {
	m.mu.Lock()
	ms, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrSessionNotFound, id)
	}
	if _, ok := ms.sess.(*unreachableSession); ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s: %w", id, ErrSessionKillOnly)
	}
	if err := m.checkAddLocked(id, nickname); err != nil && !errors.Is(err, ErrSessionManagerClosed) {
		m.mu.Unlock()
		return err
	}
	ms.info.Nickname = nickname
	m.mu.Unlock()
	defer m.notify()
	if rs, ok := ms.sess.(*RemoteSession); ok {
		return rs.Rename(nickname)
	}
	return nil
}

// Kill ends session id. Its registry file is deleted once it has ended
// (watch): when its host reports exited, or for a kill-only session, once
// its pid is gone.
func (m *SessionManager) Kill(id string) error {
	ms, err := m.get(id)
	if err != nil {
		return err
	}
	return ms.sess.Kill()
}

// Closed reports whether Shutdown has been called.
func (m *SessionManager) Closed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// Shutdown is called when the server stops. It kills quick sessions and
// drops the connections to persistent hosts, which keep running, as do
// kill-only ones. Quick hosts would exit on their own once this process's
// end closed their connections; closing them here makes that prompt. It
// waits up to SESSION_SHUTDOWN_WAIT for the sessions to be removed, so
// quick sessions' registry files are gone when it returns. Create fails
// afterward.
func (m *SessionManager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	all := make([]*managedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		all = append(all, ms)
	}
	m.mu.Unlock()
	var wait []*managedSession
	for _, ms := range all {
		switch s := ms.sess.(type) {
		case *RemoteSession:
			if ms.info.Mode == SessionQuick {
				_ = s.Kill()
			}
			_ = s.Close()
			wait = append(wait, ms)
		case *unreachableSession:
			s.close()
		default:
			_ = s.Kill()
			wait = append(wait, ms)
		}
	}
	deadline := time.NewTimer(SESSION_SHUTDOWN_WAIT)
	defer deadline.Stop()
	for _, ms := range wait {
		select {
		case <-ms.removed:
		case <-deadline.C:
			return
		}
	}
}
