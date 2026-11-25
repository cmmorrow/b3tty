package src

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// spawnInProcessHost is a SessionManagerOptions.Spawn that serves the
// session with ServeSessionHost in this process instead of starting a
// host process. The manager talks to it exactly as to a real host: over
// an owner socketpair and a Unix socket.
func spawnInProcessHost(spec SessionHostSpec) (*SpawnedHost, error) {
	if spec.Socket == "" {
		spec.Socket = filepath.Join(testSocketDir, spec.ID+".sock")
	}
	ln, err := listenSessionSocket(spec.Socket)
	if err != nil {
		return nil, err
	}
	sess, err := newLocalSession(SessionOptions{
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
		_ = ServeSessionHost(ln, sess, SessionHostConfig{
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
	_ = ours.SetDeadline(time.Now().Add(hostWait))
	hello, err := hostHandshake(ours)
	if err != nil {
		_ = sess.Kill()
		_ = ours.Close()
		return nil, err
	}
	_ = ours.SetDeadline(time.Time{})
	return &SpawnedHost{ID: spec.ID, Socket: spec.Socket, PID: os.Getpid(), Conn: ours, Hello: hello, Exited: exited}, nil
}

// realHostSpawner returns a SessionManagerOptions.Spawn that starts real
// host processes: the test binary, which TestMain turns into one.
func realHostSpawner(t *testing.T) func(SessionHostSpec) (*SpawnedHost, error) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return func(spec SessionHostSpec) (*SpawnedHost, error) {
		return SpawnSessionHost(spec, SessionHostSpawnOptions{
			Executable: exe,
			Env:        append(os.Environ(), testSessionHostEnv+"=1"),
		})
	}
}

// newTestManager returns a manager whose sockets go in a temp directory,
// shut down when the test ends.
func newTestManager(t *testing.T, spawn func(SessionHostSpec) (*SpawnedHost, error)) *SessionManager {
	t.Helper()
	dir := shortTempDir(t)
	m := NewSessionManager(SessionManagerOptions{
		Spawn:        spawn,
		SocketPath:   func(id string) (string, error) { return filepath.Join(dir, id+".sock"), nil },
		CommandSleep: func(time.Duration) {},
	})
	t.Cleanup(m.Shutdown)
	return m
}

func catSession(mode SessionMode, nickname string) NewSessionOptions {
	return NewSessionOptions{Mode: mode, Nickname: nickname, ProfileName: "default", Profile: Profile{Shell: "cat"}, Cols: 80, Rows: 24}
}

// processGone reports whether pid no longer exists (it has exited and been
// reaped).
func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func waitRemoved(t *testing.T, m *SessionManager, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, _, ok := m.Get(id)
		return !ok
	}, hostWait, 10*time.Millisecond, "session %s was not removed", id)
}

func TestSessionManager(t *testing.T) {
	t.Run("creates a quick session in a host and relays input and output", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, sess, err := m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err)
		assert.True(t, ValidSessionID(info.ID))
		assert.Equal(t, SessionQuick, info.Mode)
		assert.False(t, info.InProcess)
		assert.IsType(t, &RemoteSession{}, sess)
		got, gotInfo, ok := m.Get(info.ID)
		require.True(t, ok)
		assert.Same(t, sess, got)
		assert.Equal(t, info, gotInfo)

		var out collector
		_, err = m.Attach(info.ID, "tab1", &out, nil)
		require.NoError(t, err)
		_, err = sess.Write([]byte("quickmarker\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(out.String(), "quickmarker") }, hostWait, 5*time.Millisecond)

		list := m.List()
		require.Len(t, list, 1)
		assert.Equal(t, "tab1", list[0].ClientID)

		require.NoError(t, m.Kill(info.ID))
		waitRemoved(t, m, info.ID)
		assert.Empty(t, m.List())
	})

	t.Run("creates a persistent session that keeps its output for re-attach", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, sess, err := m.Create(catSession(SessionPersistent, "keep"))
		require.NoError(t, err)
		assert.Equal(t, SessionPersistent, info.Mode)
		assert.Equal(t, "keep", info.Nickname)

		var first collector
		_, err = m.Attach(info.ID, "tab1", &first, nil)
		require.NoError(t, err)
		_, err = sess.Write([]byte("persistmarker\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(first.String(), "persistmarker") }, hostWait, 5*time.Millisecond)
		m.Detach(info.ID, "tab1")

		var second collector
		replay, err := m.Attach(info.ID, "tab2", &second, nil)
		require.NoError(t, err)
		assert.Contains(t, string(replay), "persistmarker", "a persistent session replays its output")
	})

	t.Run("a new attach takes over and notifies the displaced client", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, sess, err := m.Create(catSession(SessionPersistent, ""))
		require.NoError(t, err)

		var a, b collector
		displaced := make(chan struct{})
		_, err = m.Attach(info.ID, "tab-a", &a, func() { close(displaced) })
		require.NoError(t, err)
		_, err = m.Attach(info.ID, "tab-b", &b, func() { t.Error("the new client must not be notified") })
		require.NoError(t, err)
		select {
		case <-displaced:
		case <-time.After(hostWait):
			t.Fatal("displaced client was not notified")
		}
		_, info, _ = m.Get(info.ID)
		assert.Equal(t, "tab-b", info.ClientID)

		// The displaced client's detach must not detach the new one.
		m.Detach(info.ID, "tab-a")
		_, err = sess.Write([]byte("aftertakeover\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(b.String(), "aftertakeover") }, hostWait, 5*time.Millisecond)
		assert.NotContains(t, a.String(), "aftertakeover")

		// Re-attaching the same client is not a take-over.
		_, err = m.Attach(info.ID, "tab-b", &b, func() {})
		require.NoError(t, err)
	})

	t.Run("a session is removed when its shell exits", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, sess, err := m.Create(NewSessionOptions{Mode: SessionQuick, Profile: Profile{Shell: "/bin/sh"}, Cols: 80, Rows: 24})
		require.NoError(t, err)
		_, err = m.Attach(info.ID, "tab", &collector{}, nil)
		require.NoError(t, err)
		_, err = sess.Write([]byte("exit 3\n"))
		require.NoError(t, err)
		waitRemoved(t, m, info.ID)
		assert.Equal(t, 3, sess.ExitCode())
	})

	t.Run("nicknames are unique among running sessions", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		first, _, err := m.Create(catSession(SessionPersistent, "work"))
		require.NoError(t, err)
		_, _, err = m.Create(catSession(SessionPersistent, "work"))
		assert.ErrorIs(t, err, ErrNicknameTaken)

		second, _, err := m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err)
		_, _, err = m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err, "an empty nickname is never taken")
		assert.ErrorIs(t, m.Rename(second.ID, "work"), ErrNicknameTaken)
		require.NoError(t, m.Rename(second.ID, "play"))
		_, info, _ := m.Get(second.ID)
		assert.Equal(t, "play", info.Nickname)
		require.NoError(t, m.Rename(first.ID, "work"), "keeping its own nickname is fine")
		assert.ErrorIs(t, m.Rename("ffffffff", "x"), ErrSessionNotFound)

		// The host learns the new nickname.
		c := dialHost(t, info.Socket)
		require.Eventually(t, func() bool { return c.hello(t).Nickname == "play" }, hostWait, 10*time.Millisecond)

		// An ended session's nickname can be reused.
		require.NoError(t, m.Kill(first.ID))
		waitRemoved(t, m, first.ID)
		_, _, err = m.Create(catSession(SessionPersistent, "work"))
		require.NoError(t, err)
	})

	t.Run("a quick session falls back to in-process when its host can't be spawned", func(t *testing.T) {
		m := newTestManager(t, func(SessionHostSpec) (*SpawnedHost, error) {
			return nil, errors.New("exec failed")
		})
		var (
			info SessionInfo
			sess Session
			err  error
		)
		logged := captureLog(func() { info, sess, err = m.Create(catSession(SessionQuick, "")) })
		require.NoError(t, err)
		assert.Contains(t, logged, "[WARN ]")
		assert.Contains(t, logged, "exec failed")
		assert.True(t, info.InProcess)
		assert.IsType(t, &localSession{}, sess)

		var out collector
		_, err = m.Attach(info.ID, "tab", &out, nil)
		require.NoError(t, err)
		_, err = sess.Write([]byte("fallbackmarker\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(out.String(), "fallbackmarker") }, hostWait, 5*time.Millisecond)
		require.NoError(t, m.Kill(info.ID))
		waitRemoved(t, m, info.ID)
	})

	t.Run("a persistent session's spawn failure is an error, not a fallback", func(t *testing.T) {
		m := newTestManager(t, func(SessionHostSpec) (*SpawnedHost, error) {
			return nil, errors.New("exec failed")
		})
		_, _, err := m.Create(catSession(SessionPersistent, ""))
		assert.ErrorContains(t, err, "exec failed")
		assert.Empty(t, m.List())
	})

	t.Run("a bad socket path falls back for a quick session", func(t *testing.T) {
		m := NewSessionManager(SessionManagerOptions{
			Spawn:        spawnInProcessHost,
			SocketPath:   func(string) (string, error) { return "", errors.New("socket path too long") },
			CommandSleep: func(time.Duration) {},
		})
		t.Cleanup(m.Shutdown)
		var info SessionInfo
		var err error
		captureLog(func() { info, _, err = m.Create(catSession(SessionQuick, "")) })
		require.NoError(t, err)
		assert.True(t, info.InProcess)
	})

	t.Run("Create fails after Shutdown", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		m.Shutdown()
		_, _, err := m.Create(catSession(SessionQuick, ""))
		assert.ErrorIs(t, err, ErrSessionManagerClosed)
	})

	t.Run("unknown ids", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		_, err := m.Attach("ffffffff", "tab", &collector{}, nil)
		assert.ErrorIs(t, err, ErrSessionNotFound)
		assert.ErrorIs(t, m.Kill("ffffffff"), ErrSessionNotFound)
		m.Detach("ffffffff", "tab") // no panic
	})
}

// TestSessionManagerRealHosts runs real host processes, to check what only
// a separate process shows: shutdown ends quick hosts and leaves persistent
// ones running.
func TestSessionManagerRealHosts(t *testing.T) {
	m := newTestManager(t, realHostSpawner(t))
	quick, _, err := m.Create(catSession(SessionQuick, ""))
	require.NoError(t, err)
	persistent, _, err := m.Create(catSession(SessionPersistent, "survivor"))
	require.NoError(t, err)
	assert.NotEqual(t, os.Getpid(), quick.PID)
	assert.False(t, processGone(quick.PID))
	assert.False(t, processGone(persistent.PID))
	t.Cleanup(func() { _ = syscall.Kill(persistent.PID, syscall.SIGKILL) })

	m.Shutdown()
	require.Eventually(t, func() bool { return processGone(quick.PID) }, hostWait, 10*time.Millisecond,
		"a quick host exits when the server shuts down")

	// The persistent host keeps running and can be re-connected.
	rs, hello, err := DialRemoteSession(persistent.Socket)
	require.NoError(t, err)
	assert.Equal(t, persistent.ID, hello.ID)
	assert.Equal(t, "survivor", hello.Nickname)
	assert.Equal(t, persistent.PID, hello.PID)
	require.NoError(t, rs.Kill())
	select {
	case <-rs.Done():
	case <-time.After(hostWait):
		t.Fatal("persistent session did not end on kill")
	}
	require.Eventually(t, func() bool { return processGone(persistent.PID) }, hostWait, 10*time.Millisecond)
}
