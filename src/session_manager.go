package src

import (
	"errors"
	"fmt"
	"io"
	"sort"
	"sync"
	"time"
)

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

// SessionManagerOptions configures NewSessionManager. The zero value is
// what the server uses.
type SessionManagerOptions struct {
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
}

// managedSession is one entry. attachMu serializes attaches and detaches,
// so the session's output target and clientID change together.
type managedSession struct {
	sess     Session
	attachMu sync.Mutex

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
	return &SessionManager{opts: opts, sessions: make(map[string]*managedSession)}
}

// Create starts a session in a new host. If a quick session's host can't be
// spawned, it runs in-process instead, so the terminal still opens; a
// persistent session can't outlive the server in-process, so its spawn
// failure is returned.
func (m *SessionManager) Create(o NewSessionOptions) (SessionInfo, Session, error) {
	id, err := m.reserve(o.Nickname)
	if err != nil {
		return SessionInfo{}, nil, err
	}
	info := SessionInfo{ID: id, Mode: o.Mode, Nickname: o.Nickname, Profile: o.ProfileName}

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

	m.mu.Lock()
	if err := m.checkAddLocked(id, o.Nickname); err != nil {
		m.mu.Unlock()
		_ = sess.Kill()
		if rs, ok := sess.(*RemoteSession); ok {
			_ = rs.Close()
		}
		return SessionInfo{}, nil, err
	}
	m.sessions[id] = &managedSession{sess: sess, info: info}
	m.mu.Unlock()

	go m.watch(id, sess)
	return info, sess, nil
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
// killed, or the connection to its host dropped.
func (m *SessionManager) watch(id string, sess Session) {
	<-sess.Done()
	m.mu.Lock()
	ms, ok := m.sessions[id]
	if ok && ms.sess == sess {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	Debugf("session %s ended with exit code %d", id, sess.ExitCode())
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
	return ms.sess, ms.info, true
}

// List describes every live session, oldest first.
func (m *SessionManager) List() []SessionInfo {
	m.mu.Lock()
	list := make([]SessionInfo, 0, len(m.sessions))
	for _, ms := range m.sessions {
		list = append(list, ms.info)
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
	ms, err := m.get(id)
	if err != nil {
		return nil, err
	}
	ms.attachMu.Lock()
	defer ms.attachMu.Unlock()
	replay, err := ms.sess.Attach(w)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	prev, notify := ms.info.ClientID, ms.onTakeover
	ms.info.ClientID, ms.onTakeover = clientID, onTakeover
	m.mu.Unlock()
	if prev != "" && prev != clientID && notify != nil {
		notify()
	}
	return replay, nil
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
	if err := m.checkAddLocked(id, nickname); err != nil && !errors.Is(err, ErrSessionManagerClosed) {
		m.mu.Unlock()
		return err
	}
	ms.info.Nickname = nickname
	m.mu.Unlock()
	if rs, ok := ms.sess.(*RemoteSession); ok {
		return rs.Rename(nickname)
	}
	return nil
}

// Kill ends session id.
func (m *SessionManager) Kill(id string) error {
	ms, err := m.get(id)
	if err != nil {
		return err
	}
	return ms.sess.Kill()
}

// Shutdown is called when the server stops. It kills quick sessions and
// drops the connections to persistent hosts, which keep running. Quick
// hosts would exit on their own once this process's end closed their
// connections; closing them here makes that prompt. Create fails
// afterward.
func (m *SessionManager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	all := make([]*managedSession, 0, len(m.sessions))
	for _, ms := range m.sessions {
		all = append(all, ms)
	}
	m.mu.Unlock()
	for _, ms := range all {
		rs, remote := ms.sess.(*RemoteSession)
		if ms.info.Mode == SessionQuick || !remote {
			_ = ms.sess.Kill()
		}
		if remote {
			_ = rs.Close()
		}
	}
}
