package session

// Test support: hooks that let tests outside this package (src's handler
// tests) run sessions without host processes and put a manager into states
// that otherwise need a misbehaving host. Nothing in b3tty itself calls them.

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// SpawnInProcessHost returns a ManagerOptions.Spawn that serves each
// session with ServeHost in this process instead of starting a
// host process. The manager talks to it exactly as to a real host: over
// an owner socketpair and a Unix socket. A spec that names no socket gets one
// in socketDir.
func SpawnInProcessHost(socketDir string) func(HostSpec) (*SpawnedHost, error) {
	return func(spec HostSpec) (*SpawnedHost, error) {
		if spec.Socket == "" {
			spec.Socket = filepath.Join(socketDir, spec.ID+".sock")
		}
		ln, err := listenSessionSocket(spec.Socket)
		if err != nil {
			return nil, err
		}
		sess, err := newLocalSession(LocalOptions{
			ID:           spec.ID,
			Mode:         spec.Mode,
			Profile:      spec.Profile,
			Env:          spec.Env,
			Cols:         spec.Cols,
			Rows:         spec.Rows,
			CommandSleep: func(time.Duration) {},
		})
		if err != nil {
			_ = ln.Close()
			return nil, err
		}
		oursFile, theirsFile, err := socketPair()
		if err != nil {
			_ = sess.Kill()
			_ = ln.Close()
			return nil, err
		}
		ours, err1 := net.FileConn(oursFile)
		theirs, err2 := net.FileConn(theirsFile)
		_ = oursFile.Close()
		_ = theirsFile.Close()
		if err := errors.Join(err1, err2); err != nil {
			_ = sess.Kill()
			_ = ln.Close()
			return nil, err
		}
		exited := make(chan struct{})
		go func() {
			_ = ServeHost(ln, sess, HostConfig{
				Mode:      spec.Mode,
				Nickname:  spec.Nickname,
				Profile:   spec.ProfileName,
				PID:       os.Getpid(),
				Cols:      spec.Cols,
				Rows:      spec.Rows,
				CreatedAt: time.Now(),
				Owner:     theirs,
			})
			close(exited)
		}()
		_ = ours.SetDeadline(time.Now().Add(HOST_START_TIMEOUT))
		hello, err := hostHandshake(ours)
		if err != nil {
			_ = sess.Kill()
			_ = ours.Close()
			return nil, err
		}
		_ = ours.SetDeadline(time.Time{})
		return &SpawnedHost{ID: spec.ID, Socket: spec.Socket, PID: os.Getpid(), Conn: ours, Hello: hello, Exited: exited}, nil
	}
}

// DropConnection closes the connection to the host as if it had been lost,
// without telling the manager: it reconnects or ends the session as it
// would after a real drop.
func (s *Remote) DropConnection() error {
	return s.conn.Close()
}

// AdoptKillOnly lists a session whose host can only be killed (by
// SIGKILL to info.PID), as the startup scan lists a host that doesn't
// answer. check says what runs at that pid; interval is how often the
// session polls it.
func (m *Manager) AdoptKillOnly(info Info, token string, check func(pid int, id string) HostProcessState, interval time.Duration) error {
	return m.adopt(newUnreachableSession(info.ID, info.PID, syscall.SIGKILL, check, interval), info, token)
}
