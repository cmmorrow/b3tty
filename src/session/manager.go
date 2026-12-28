package session

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/cmmorrow/b3tty/src/auth"
	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/cmmorrow/b3tty/src/profile"
)

// SHUTDOWN_WAIT bounds how long Shutdown waits for the sessions it
// ends to be removed, registry files included.
const SHUTDOWN_WAIT = 3 * time.Second

// The session manager is the server's in-memory table of live sessions.
// Each one normally runs in its own session host process, reached through a
// Remote over the connection SpawnHost returns. It knows
// which client (WebSocket) each session is attached to, so a new attach can
// take the session over and tell the client it displaced.

var (
	// ErrNotFound is returned for an id that names no live session.
	ErrNotFound = errors.New("session not found")
	// ErrNicknameTaken is returned for a nickname another running session
	// already has.
	ErrNicknameTaken = errors.New("nickname is already used by a running session")
	// ErrManagerClosed is returned by Create after Shutdown.
	ErrManagerClosed = errors.New("session manager is shut down")
	// ErrAttached is the error of an attach that won't take over
	// (AttachDetached, Reattach) for a session another client has.
	ErrAttached = errors.New("a client is attached to the session")
)

// ManagerOptions configures NewManager. The server sets
// RegistryDir and CommandSleep and leaves the rest zero.
type ManagerOptions struct {
	// RegistryDir is where each session's registry file goes
	// (registry.go); "" keeps no registry, as in most tests.
	RegistryDir string
	// Dial connects to a recorded host for the startup scan; nil means
	// DialRemote with SCAN_HELLO_TIMEOUT.
	Dial func(socket string) (*Remote, HelloReplyMsg, error)
	// HostProcess checks a recorded pid; nil means checkHostProcess.
	HostProcess func(pid int, id string) HostProcessState
	// PollInterval overrides UNREACHABLE_POLL_INTERVAL.
	PollInterval time.Duration
	// Spawn starts a host; nil means SpawnHost with default
	// options. Tests replace it to run hosts in-process.
	Spawn func(HostSpec) (*SpawnedHost, error)
	// SocketPath returns a new session's socket path; nil means the
	// default placement (SocketPath).
	SocketPath func(id string) (string, error)
	// CommandSleep is passed to quick sessions, which run in-process.
	CommandSleep func(time.Duration)
}

// Manager tracks the server's live sessions. Its mutex guards only
// the map and each entry's fields and is never held across I/O.
type Manager struct {
	opts ManagerOptions

	mu       sync.Mutex
	sessions map[string]*managedSession
	// redialing holds the tokens, by id, of sessions out of the list while
	// reconnect dials their host again.
	redialing map[string]string
	closed    bool
	onChange  func()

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

	// Guarded by Manager.mu.
	info       Info
	onTakeover func()
}

// Info describes a live session.
type Info struct {
	ID       string
	Mode     Mode
	Nickname string
	Profile  string
	// ClientID is the attached client, or "".
	ClientID string
	// InProcess is set for a quick session, which runs in the server
	// rather than in a host.
	InProcess bool
	// Socket and PID locate the session's host.
	Socket    string
	PID       int
	CreatedAt time.Time
	// DetachedAt is when a tab last detached, zero if none has (see
	// LastUsed).
	DetachedAt time.Time
	// Cols and Rows are the pty's size, as last set through the manager.
	Cols, Rows uint16
	// State is attached or detached, or for a session whose host can only
	// be killed, not-responding or needs-old-version.
	State State
}

// LastUsed is when the session was last in use: when a tab last detached,
// or for one never detached, when it was created.
func (i Info) LastUsed() time.Time {
	if i.DetachedAt.IsZero() {
		return i.CreatedAt
	}
	return i.DetachedAt
}

// CreateOptions describes a session for Create.
type CreateOptions struct {
	Mode        Mode
	Nickname    string
	ProfileName string
	Profile     profile.Profile
	Cols, Rows  uint16
}

// NewManager returns an empty manager.
func NewManager(opts ManagerOptions) *Manager {
	if opts.Spawn == nil {
		opts.Spawn = func(spec HostSpec) (*SpawnedHost, error) {
			return SpawnHost(spec, SpawnOptions{})
		}
	}
	if opts.Dial == nil {
		opts.Dial = func(socket string) (*Remote, HelloReplyMsg, error) {
			return dialRemoteSession(socket, SCAN_HELLO_TIMEOUT)
		}
	}
	if opts.HostProcess == nil {
		opts.HostProcess = checkHostProcess
	}
	if opts.PollInterval <= 0 {
		opts.PollInterval = UNREACHABLE_POLL_INTERVAL
	}
	return &Manager{opts: opts, sessions: make(map[string]*managedSession), redialing: make(map[string]string), changed: make(chan struct{}, 1)}
}

// OnChange sets f to run whenever the session list changes: a session is
// created, adopted, renamed, attached, detached or removed. f runs on its
// own goroutine, never under the manager's locks, so it may call List.
func (m *Manager) OnChange(f func()) {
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
func (m *Manager) notify() {
	select {
	case m.changed <- struct{}{}:
	default:
	}
}

// Create starts a session. A persistent session runs in a new host, which
// outlives the server, and gets a registry file; a spawn failure or a
// failure to write that file is returned, since without it no later server
// could find the session. A quick session belongs to its tab and ends with
// the server, so it runs in the server process, as quick sessions always
// did, with no host and no registry file.
func (m *Manager) Create(o CreateOptions) (Info, Session, error) {
	id, err := m.reserve(o.Nickname)
	if err != nil {
		return Info{}, nil, err
	}
	info := Info{ID: id, Mode: o.Mode, Nickname: o.Nickname, Profile: o.ProfileName, Cols: o.Cols, Rows: o.Rows}

	var sess Session
	if o.Mode == ModeQuick {
		local, err := newLocalSession(LocalOptions{
			ID:           id,
			Mode:         o.Mode,
			Profile:      o.Profile,
			Cols:         o.Cols,
			Rows:         o.Rows,
			CommandSleep: m.opts.CommandSleep,
		})
		if err != nil {
			return Info{}, nil, err
		}
		sess = local
		info.InProcess = true
		info.CreatedAt = time.Now()
	} else if sess, err = m.spawn(id, o, &info); err != nil {
		return Info{}, nil, err
	}
	ms := &managedSession{sess: sess, info: info, removed: make(chan struct{})}
	abandon := func(err error) (Info, Session, error) {
		_ = sess.Kill()
		if rs, ok := sess.(*Remote); ok {
			_ = rs.Close()
		}
		if ms.hasRecord {
			m.removeRecord(id)
		}
		return Info{}, nil, err
	}

	if o.Mode == ModePersistent {
		if ms.token, err = auth.GenerateToken(auth.TOKEN_LENGTH); err != nil {
			return abandon(fmt.Errorf("session token: %w", err))
		}
	}
	if m.opts.RegistryDir != "" && !info.InProcess {
		if err := writeSessionRecord(m.opts.RegistryDir, newSessionRecord(info, ms.token)); err != nil {
			if o.Mode == ModePersistent {
				return abandon(err)
			}
			logger.Warnf("session %s: %v", id, err)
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
func (m *Manager) adopt(sess Session, info Info, token string) error {
	ms := &managedSession{sess: sess, token: token, hasRecord: true, removed: make(chan struct{})}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return ErrManagerClosed
	}
	if _, dup := m.sessions[info.ID]; dup {
		m.mu.Unlock()
		return fmt.Errorf("session %s is already in the list", info.ID)
	}
	clash := m.checkAddLocked(info.ID, info.Nickname) != nil
	if clash {
		logger.Warnf("session %s: clearing nickname %q, which another session already has", info.ID, info.Nickname)
		info.Nickname = ""
	}
	ms.info = info
	m.sessions[info.ID] = ms
	m.mu.Unlock()
	if rs, ok := sess.(*Remote); ok && clash {
		_ = rs.Rename("")
	}
	go m.watch(info.ID, ms)
	m.notify()
	return nil
}

// removeRecord deletes session id's registry file, if there is a registry.
func (m *Manager) removeRecord(id string) {
	if m.opts.RegistryDir == "" {
		return
	}
	if err := removeSessionRecord(m.opts.RegistryDir, id); err != nil {
		logger.Warnf("session %s: remove registry file: %v", id, err)
	}
}

// withState fills in info.State from its client, unless it is a kill-only
// state.
func withState(info Info) Info {
	if info.State == sessionStateNone || info.State == StateAttached || info.State == StateDetached {
		info.State = StateDetached
		if info.ClientID != "" {
			info.State = StateAttached
		}
	}
	return info
}

// reserve checks that the manager is open and nickname is free, and
// returns a new id no live session has. The nickname is checked again when
// the session is added, since the spawn runs unlocked.
func (m *Manager) reserve(nickname string) (string, error) {
	for {
		id, err := NewID()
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

func (m *Manager) checkAddLocked(id, nickname string) error {
	if m.closed {
		return ErrManagerClosed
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

func (m *Manager) spawn(id string, o CreateOptions, info *Info) (Session, error) {
	spec := HostSpec{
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
func (m *Manager) watch(id string, ms *managedSession) {
	defer close(ms.removed)
	sess := ms.sess
	<-sess.Done()
	ended := true
	dropped := false
	if rs, ok := sess.(*Remote); ok {
		ended = rs.GotExited()
		dropped = !ended && !rs.wasClosed()
	}
	m.mu.Lock()
	info := ms.info
	closed := m.closed
	redial := dropped && !closed && info.Mode != ModeQuick
	if cur, ok := m.sessions[id]; ok && cur == ms {
		delete(m.sessions, id)
	}
	if redial {
		// In the same step as the removal, so Pending never misses it.
		m.redialing[id] = ms.token
	}
	m.mu.Unlock()
	defer m.notify()

	switch {
	case ended:
		code := fmt.Sprint(sess.ExitCode())
		if _, ok := sess.(*unreachableSession); ok {
			// Signalled by pid, or gone on its own: no one got its code.
			code = "unknown"
			removeStaleSocket(info.Socket)
		}
		logger.Infof("session %s %q (%s) ended with exit code %s at %s",
			id, info.Nickname, info.Mode, code, time.Now().Format(time.RFC3339))
	case info.Mode == ModeQuick:
		// A quick session runs in the server and has no host to keep.
		logger.Debugf("session %s: quick session closed", id)
	case redial:
		// The connection broke but the host may still be running: dial it
		// again, or list it as kill-only, so it never goes unlisted.
		m.reconnect(info, ms.token)
		m.mu.Lock()
		delete(m.redialing, id)
		m.mu.Unlock()
		return
	default:
		logger.Debugf("session %s: disconnected from its host; keeping its registry file", id)
		return
	}
	if ms.hasRecord {
		m.removeRecord(id)
	}
}

func (m *Manager) get(id string) (*managedSession, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	return ms, nil
}

// Get returns a live session and its description.
func (m *Manager) Get(id string) (Session, Info, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok {
		return nil, Info{}, false
	}
	return ms.sess, withState(ms.info), true
}

// SessionToken returns persistent session id's own token, which its URL
// carries. Quick sessions have none. A session whose host is being dialed
// again still has its token.
func (m *Manager) SessionToken(id string) (string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	token := m.redialing[id]
	if ms, ok := m.sessions[id]; ok {
		token = ms.token
	}
	return token, token != ""
}

// Pending reports whether a session Get or Resolve didn't find may still be
// back: its host is being dialed again, it came back meanwhile, or the
// manager is shut down, which leaves persistent sessions running. If not,
// session id is gone for good.
func (m *Manager) Pending(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, live := m.sessions[id]
	_, redialing := m.redialing[id]
	return m.closed || live || redialing
}

// ValidSessionToken reports whether token is session id's own token,
// compared in constant time like the run token (auth.ValidToken). An empty
// token is never valid.
func (m *Manager) ValidSessionToken(id, token string) bool {
	want, ok := m.SessionToken(id)
	return ok && token != "" && auth.ValidToken(token, want)
}

// AnyValidSessionToken reports whether token is some live persistent
// session's own token, comparing it with every one in constant time.
func (m *Manager) AnyValidSessionToken(token string) bool {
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
		if auth.ValidToken(token, want) {
			found = true
		}
	}
	return found
}

// Resolve returns the id of the live session that name names: a session
// id, or else a session's nickname.
func (m *Manager) Resolve(name string) (string, bool) {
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
func (m *Manager) Resize(id string, cols, rows uint16) error {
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
func (m *Manager) List() []Info {
	m.mu.Lock()
	list := make([]Info, 0, len(m.sessions))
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
func (m *Manager) Attach(id, clientID string, w io.Writer, onTakeover func()) ([]byte, error) {
	replay, _, err := m.AttachScreen(id, clientID, w, onTakeover)
	return replay, err
}

// AttachScreen is Attach that also reports whether the replay left the
// alternate screen on, for sessions that know (false for the rest).
func (m *Manager) AttachScreen(id, clientID string, w io.Writer, onTakeover func()) (replay []byte, altScreen bool, err error) {
	return m.attachScreen(id, clientID, w, onTakeover, nil)
}

// AttachDetached is AttachScreen for a session no client is attached to:
// it fails with ErrAttached rather than take the session over. The check
// and the attach are one step, so two callers can't both get the session.
func (m *Manager) AttachDetached(id, clientID string, w io.Writer, onTakeover func()) (replay []byte, altScreen bool, err error) {
	return m.Reattach(id, clientID, "", w, onTakeover)
}

// Reattach is AttachDetached for a client reconnecting after its connection
// dropped: it may also replace previous, its own earlier client id, which is
// still attached if the server hasn't noticed the drop yet.
func (m *Manager) Reattach(id, clientID, previous string, w io.Writer, onTakeover func()) (replay []byte, altScreen bool, err error) {
	return m.attachScreen(id, clientID, w, onTakeover, func(current string) bool {
		return current == "" || current == previous
	})
}

// RestoreCandidates lists the sessions a tab can re-attach to without
// taking one over: persistent, detached and not kill-only, most recently
// used (LastUsed) first.
func (m *Manager) RestoreCandidates() []Info {
	var list []Info
	for _, info := range m.List() {
		if info.Mode == ModePersistent && info.State == StateDetached {
			list = append(list, info)
		}
	}
	sort.SliceStable(list, func(i, j int) bool {
		return list[i].LastUsed().After(list[j].LastUsed())
	})
	return list
}

// attachScreen attaches clientID, unless mayReplace is set and says no to the
// client now attached ("" for none), which fails with ErrAttached.
func (m *Manager) attachScreen(id, clientID string, w io.Writer, onTakeover func(), mayReplace func(current string) bool) (replay []byte, altScreen bool, err error) {
	ms, err := m.get(id)
	if err != nil {
		return nil, false, err
	}
	ms.attachMu.Lock()
	defer ms.attachMu.Unlock()
	if mayReplace != nil {
		m.mu.Lock()
		current := ms.info.ClientID
		m.mu.Unlock()
		if !mayReplace(current) {
			return nil, false, ErrAttached
		}
	}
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
func (m *Manager) Detach(id, clientID string) {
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
		ms.info.DetachedAt = time.Now()
	}
	m.mu.Unlock()
	if ours {
		ms.sess.Detach()
		m.notify()
	}
}

// Rename sets session id's nickname, which must be unique among running
// sessions ("" clears it).
func (m *Manager) Rename(id, nickname string) error {
	m.mu.Lock()
	ms, ok := m.sessions[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if _, ok := ms.sess.(*unreachableSession); ok {
		m.mu.Unlock()
		return fmt.Errorf("session %s: %w", id, ErrKillOnly)
	}
	if err := m.checkAddLocked(id, nickname); err != nil && !errors.Is(err, ErrManagerClosed) {
		m.mu.Unlock()
		return err
	}
	ms.info.Nickname = nickname
	m.mu.Unlock()
	defer m.notify()
	if rs, ok := ms.sess.(*Remote); ok {
		return rs.Rename(nickname)
	}
	return nil
}

// Kill ends session id. Its registry file is deleted once it has ended
// (watch): when its host reports exited, or for a kill-only session, once
// its pid is gone.
func (m *Manager) Kill(id string) error {
	ms, err := m.get(id)
	if err != nil {
		return err
	}
	return ms.sess.Kill()
}

// Closed reports whether Shutdown has been called.
func (m *Manager) Closed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// Shutdown is called when the server stops. It kills quick sessions, which
// run in the server, and drops the connections to persistent hosts, which
// keep running, as do kill-only ones. It waits up to SHUTDOWN_WAIT
// for the killed sessions to be removed. Create fails afterward.
func (m *Manager) Shutdown() {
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
		case *Remote:
			if ms.info.Mode == ModeQuick {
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
	deadline := time.NewTimer(SHUTDOWN_WAIT)
	defer deadline.Stop()
	for _, ms := range wait {
		select {
		case <-ms.removed:
		case <-deadline.C:
			return
		}
	}
}
