// Package sessiontest has helpers for tests outside the session package
// that run real sessions: src's handler tests. Only tests import it.
//
// The session package's own tests keep private copies of these: a test
// inside package session can't import a package that imports session.
package sessiontest

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/session"
	"github.com/stretchr/testify/require"
)

// HostWait bounds how long a test waits for a host to do something.
const HostWait = 5 * time.Second

// HostEnv, set to "1", makes a test binary act as `b3tty session-host`
// (see RunHostIfAsked), so tests can start real host processes.
const HostEnv = "B3TTY_TEST_SESSION_HOST"

// RunHostIfAsked turns the test binary into a session host, and exits,
// when HostEnv is set. Call it first in TestMain.
func RunHostIfAsked() {
	if os.Getenv(HostEnv) == "1" {
		os.Exit(session.RunHostProcess())
	}
}

// RealHostSpawner returns a ManagerOptions.Spawn that starts real host
// processes: the test binary, which RunHostIfAsked turns into one.
func RealHostSpawner(t *testing.T) func(session.HostSpec) (*session.SpawnedHost, error) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return func(spec session.HostSpec) (*session.SpawnedHost, error) {
		return session.SpawnHost(spec, session.SpawnOptions{
			Executable: exe,
			Env:        append(os.Environ(), HostEnv+"=1"),
		})
	}
}

// NewTestManager returns a manager whose sockets go in a temp directory,
// shut down when the test ends.
func NewTestManager(t *testing.T, spawn func(session.HostSpec) (*session.SpawnedHost, error)) *session.Manager {
	t.Helper()
	dir := ShortTempDir(t)
	m := session.NewManager(session.ManagerOptions{
		Spawn:        spawn,
		SocketPath:   func(id string) (string, error) { return filepath.Join(dir, id+".sock"), nil },
		CommandSleep: func(time.Duration) {},
	})
	t.Cleanup(m.Shutdown)
	return m
}

// ShortTempDir returns a temp directory short enough for a socket path;
// t.TempDir's, which include the test name, can pass the sun_path limit.
func ShortTempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "b3h")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// WaitRemoved waits until m no longer lists id.
func WaitRemoved(t *testing.T, m *session.Manager, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, _, ok := m.Get(id)
		return !ok
	}, HostWait, 10*time.Millisecond, "session %s was not removed", id)
}

// ProcessGone reports whether pid no longer exists (it has exited and been
// reaped).
func ProcessGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

// ChildProcess starts a long-running process to stand in for a host. Its
// done channel is closed once it has exited and been reaped.
func ChildProcess(t *testing.T) (pid int, done <-chan struct{}) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	require.NoError(t, cmd.Start())
	ch := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(ch)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-ch
	})
	return cmd.Process.Pid, ch
}

// HostWhileRunning is a ManagerOptions.HostProcess fake: the pid is the
// host until done.
func HostWhileRunning(done <-chan struct{}) func(int, string) session.HostProcessState {
	return func(int, string) session.HostProcessState {
		select {
		case <-done:
			return session.HostProcessGone
		default:
			return session.HostProcessHost
		}
	}
}

// Collector is a concurrency-safe io.Writer that records what a session
// delivers to it.
type Collector struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *Collector) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

func (c *Collector) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}
