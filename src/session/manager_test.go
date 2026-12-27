package session

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realHostSpawner returns a ManagerOptions.Spawn that starts real
// host processes: the test binary, which TestMain turns into one.
func realHostSpawner(t *testing.T) func(HostSpec) (*SpawnedHost, error) {
	t.Helper()
	exe, err := os.Executable()
	require.NoError(t, err)
	return func(spec HostSpec) (*SpawnedHost, error) {
		return SpawnHost(spec, SpawnOptions{
			Executable: exe,
			Env:        append(os.Environ(), testSessionHostEnv+"=1"),
		})
	}
}

// newTestManager returns a manager whose sockets go in a temp directory,
// shut down when the test ends.
func newTestManager(t *testing.T, spawn func(HostSpec) (*SpawnedHost, error)) *Manager {
	t.Helper()
	dir := shortTempDir(t)
	m := NewManager(ManagerOptions{
		Spawn:        spawn,
		SocketPath:   func(id string) (string, error) { return filepath.Join(dir, id+".sock"), nil },
		CommandSleep: func(time.Duration) {},
	})
	t.Cleanup(m.Shutdown)
	return m
}

func catSession(mode Mode, nickname string) CreateOptions {
	return CreateOptions{Mode: mode, Nickname: nickname, ProfileName: "default", Profile: profile.Profile{Shell: "cat"}, Cols: 80, Rows: 24}
}

// processGone reports whether pid no longer exists (it has exited and been
// reaped).
func processGone(pid int) bool {
	return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
}

func waitRemoved(t *testing.T, m *Manager, id string) {
	t.Helper()
	require.Eventually(t, func() bool {
		_, _, ok := m.Get(id)
		return !ok
	}, hostWait, 10*time.Millisecond, "session %s was not removed", id)
}

func TestSessionManager(t *testing.T) {
	t.Run("creates a quick session in the server and relays input and output", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, sess, err := m.Create(catSession(ModeQuick, ""))
		require.NoError(t, err)
		assert.True(t, ValidID(info.ID))
		assert.Equal(t, ModeQuick, info.Mode)
		assert.True(t, info.InProcess)
		assert.IsType(t, &localSession{}, sess)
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
		info, sess, err := m.Create(catSession(ModePersistent, "keep"))
		require.NoError(t, err)
		assert.Equal(t, ModePersistent, info.Mode)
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
		info, sess, err := m.Create(catSession(ModePersistent, ""))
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
		info, sess, err := m.Create(CreateOptions{Mode: ModeQuick, Profile: profile.Profile{Shell: "/bin/sh"}, Cols: 80, Rows: 24})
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
		first, _, err := m.Create(catSession(ModePersistent, "work"))
		require.NoError(t, err)
		_, _, err = m.Create(catSession(ModePersistent, "work"))
		assert.ErrorIs(t, err, ErrNicknameTaken)

		second, _, err := m.Create(catSession(ModePersistent, ""))
		require.NoError(t, err)
		_, _, err = m.Create(catSession(ModeQuick, ""))
		require.NoError(t, err, "an empty nickname is never taken")
		assert.ErrorIs(t, m.Rename(second.ID, "work"), ErrNicknameTaken)
		require.NoError(t, m.Rename(second.ID, "play"))
		_, info, _ := m.Get(second.ID)
		assert.Equal(t, "play", info.Nickname)
		require.NoError(t, m.Rename(first.ID, "work"), "keeping its own nickname is fine")
		assert.ErrorIs(t, m.Rename("ffffffff", "x"), ErrNotFound)

		// The host learns the new nickname.
		c := dialHost(t, info.Socket)
		require.Eventually(t, func() bool { return c.hello(t).Nickname == "play" }, hostWait, 10*time.Millisecond)

		// An ended session's nickname can be reused.
		require.NoError(t, m.Kill(first.ID))
		waitRemoved(t, m, first.ID)
		_, _, err = m.Create(catSession(ModePersistent, "work"))
		require.NoError(t, err)
	})

	t.Run("a quick session never spawns a host", func(t *testing.T) {
		spawned := false
		m := newTestManager(t, func(HostSpec) (*SpawnedHost, error) {
			spawned = true
			return nil, errors.New("exec failed")
		})
		info, sess, err := m.Create(catSession(ModeQuick, ""))
		require.NoError(t, err)
		assert.False(t, spawned)
		assert.True(t, info.InProcess)
		assert.Zero(t, info.PID)
		assert.Empty(t, info.Socket)
		require.NoError(t, m.Kill(info.ID))
		waitRemoved(t, m, info.ID)
		<-sess.Done()
	})

	t.Run("a persistent session's spawn failure is an error, not a fallback", func(t *testing.T) {
		m := newTestManager(t, func(HostSpec) (*SpawnedHost, error) {
			return nil, errors.New("exec failed")
		})
		_, _, err := m.Create(catSession(ModePersistent, ""))
		assert.ErrorContains(t, err, "exec failed")
		assert.Empty(t, m.List())
	})

	t.Run("Create fails after Shutdown", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		m.Shutdown()
		_, _, err := m.Create(catSession(ModeQuick, ""))
		assert.ErrorIs(t, err, ErrManagerClosed)
	})

	t.Run("unknown ids", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		_, err := m.Attach("ffffffff", "tab", &collector{}, nil)
		assert.ErrorIs(t, err, ErrNotFound)
		assert.ErrorIs(t, m.Kill("ffffffff"), ErrNotFound)
		m.Detach("ffffffff", "tab") // no panic
	})
}

// TestSessionManagerRealHosts runs a real host process, to check what only
// a separate process shows: shutdown ends quick sessions, which run in the
// server, and leaves persistent hosts running.
func TestSessionManagerRealHosts(t *testing.T) {
	m := newTestManager(t, realHostSpawner(t))
	_, quick, err := m.Create(catSession(ModeQuick, ""))
	require.NoError(t, err)
	persistent, _, err := m.Create(catSession(ModePersistent, "survivor"))
	require.NoError(t, err)
	assert.NotEqual(t, os.Getpid(), persistent.PID)
	assert.False(t, processGone(persistent.PID))
	t.Cleanup(func() { _ = syscall.Kill(persistent.PID, syscall.SIGKILL) })

	m.Shutdown()
	select {
	case <-quick.Done():
	case <-time.After(hostWait):
		t.Fatal("a quick session ends when the server shuts down")
	}

	// The persistent host keeps running and can be re-connected.
	rs, hello, err := DialRemote(persistent.Socket)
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

// keepHostKillable holds a second connection to the in-process host on
// socket and kills the session through it when the test ends, for tests
// in which the manager drops the host and removes its socket.
func keepHostKillable(t *testing.T, socket string) {
	t.Helper()
	rs, _, err := DialRemote(socket)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = rs.Kill()
		select {
		case <-rs.Done():
		case <-time.After(hostWait):
		}
		_ = rs.Close()
	})
}

func TestSessionManagerConnectionDrop(t *testing.T) {
	t.Run("reconnects to a host that is still running", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, ManagerOptions{})
		info, sess, err := m.Create(catSession(ModePersistent, "kept"))
		require.NoError(t, err)
		token, _ := m.SessionToken(info.ID)

		logged := captureLog(func() {
			require.NoError(t, sess.(*Remote).DropConnection())
			require.Eventually(t, func() bool {
				cur, _, ok := m.Get(info.ID)
				return ok && cur != sess
			}, hostWait, 10*time.Millisecond, "the session is back in the list")
		})
		assert.Contains(t, logged, "reconnected to its host")
		assert.True(t, recordExists(dir, info.ID))
		_, got, _ := m.Get(info.ID)
		assert.Equal(t, "kept", got.Nickname)
		assert.Equal(t, StateDetached, got.State)
		assert.True(t, m.ValidSessionToken(info.ID, token), "it keeps its token")

		var out collector
		_, err = m.Attach(info.ID, "c", &out, nil)
		require.NoError(t, err)
		cur, _, _ := m.Get(info.ID)
		_, err = cur.Write([]byte("again\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(out.String(), "again") }, hostWait, 5*time.Millisecond)
	})

	t.Run("lists a host that is alive but doesn't answer as not responding", func(t *testing.T) {
		dir := shortTempDir(t)
		alive := make(chan struct{})
		m := newRegistryManager(t, dir, ManagerOptions{
			Dial: func(string) (*Remote, HelloReplyMsg, error) {
				return nil, HelloReplyMsg{}, errors.New("no answer")
			},
			HostProcess: hostWhileRunning(alive),
		})
		info, sess, err := m.Create(catSession(ModePersistent, "hung"))
		require.NoError(t, err)
		t.Cleanup(func() { killHostAt(info.Socket) })

		require.NoError(t, sess.(*Remote).DropConnection())
		require.Eventually(t, func() bool {
			_, got, ok := m.Get(info.ID)
			return ok && got.State == StateNotResponding
		}, hostWait, 10*time.Millisecond, "it stays listed, kill only")
		assert.True(t, recordExists(dir, info.ID))

		// The in-process host's pid is this test's: let it go rather than
		// signalling it.
		close(alive)
		waitRemoved(t, m, info.ID)
	})

	t.Run("a host that is gone ends the session", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, ManagerOptions{
			Dial: func(string) (*Remote, HelloReplyMsg, error) {
				return nil, HelloReplyMsg{}, errors.New("refused")
			},
			HostProcess: func(int, string) HostProcessState { return HostProcessGone },
		})
		info, sess, err := m.Create(catSession(ModePersistent, ""))
		require.NoError(t, err)
		keepHostKillable(t, info.Socket)
		logged := captureLog(func() {
			require.NoError(t, sess.(*Remote).DropConnection())
			waitRecordGone(t, dir, info.ID)
		})
		assert.Contains(t, logged, "ended with exit code unknown")
		_, _, ok := m.Get(info.ID)
		assert.False(t, ok)
	})
}

// spawnInProcessHost is a ManagerOptions.Spawn that serves sessions in this
// process, with their sockets in testSocketDir.
func spawnInProcessHost(spec HostSpec) (*SpawnedHost, error) {
	return SpawnInProcessHost(testSocketDir)(spec)
}

func TestSessionManagerRestoreCandidates(t *testing.T) {
	t.Run("lists detached persistent sessions, most recently detached first", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		never, _, err := m.Create(catSession(ModePersistent, "never"))
		require.NoError(t, err)
		older, _, err := m.Create(catSession(ModePersistent, "older"))
		require.NoError(t, err)
		newer, _, err := m.Create(catSession(ModePersistent, "newer"))
		require.NoError(t, err)
		busy, _, err := m.Create(catSession(ModePersistent, "busy"))
		require.NoError(t, err)
		quick, _, err := m.Create(catSession(ModeQuick, ""))
		require.NoError(t, err)

		var w collector
		for _, id := range []string{older.ID, newer.ID, busy.ID, quick.ID} {
			_, err := m.Attach(id, "tab-"+id, &w, nil)
			require.NoError(t, err)
		}
		m.Detach(older.ID, "tab-"+older.ID)
		time.Sleep(10 * time.Millisecond)
		m.Detach(newer.ID, "tab-"+newer.ID)

		var ids []string
		for _, info := range m.RestoreCandidates() {
			ids = append(ids, info.ID)
		}
		// never was created before the others were detached, so it is the
		// least recently used; busy and the quick session are attached.
		assert.Equal(t, []string{newer.ID, older.ID, never.ID}, ids)
	})

	t.Run("AttachDetached never takes a session over", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		info, _, err := m.Create(catSession(ModePersistent, ""))
		require.NoError(t, err)

		var a, b collector
		_, _, err = m.AttachDetached(info.ID, "tab-a", &a, func() { t.Error("tab-a must not be taken over") })
		require.NoError(t, err)
		_, _, err = m.AttachDetached(info.ID, "tab-b", &b, nil)
		assert.ErrorIs(t, err, ErrAttached)
		_, cur, _ := m.Get(info.ID)
		assert.Equal(t, "tab-a", cur.ClientID)

		m.Detach(info.ID, "tab-a")
		_, cur, _ = m.Get(info.ID)
		assert.False(t, cur.DetachedAt.IsZero(), "a detach is recorded")
		_, _, err = m.AttachDetached(info.ID, "tab-b", &b, nil)
		require.NoError(t, err)
	})

	t.Run("an adopted session keeps the detach time its host reports", func(t *testing.T) {
		dir := shortTempDir(t)
		m1 := newRegistryManager(t, dir, ManagerOptions{})
		info, _, err := m1.Create(catSession(ModePersistent, "kept"))
		require.NoError(t, err)
		var w collector
		_, err = m1.Attach(info.ID, "tab", &w, nil)
		require.NoError(t, err)
		before := time.Now()
		// The server going away detaches the tab, as far as the host knows.
		m1.Shutdown()
		require.Eventually(t, func() bool {
			rs, hello, err := dialRemoteSession(info.Socket, hostWait)
			if err != nil {
				return false
			}
			_ = rs.Close()
			return !hello.DetachedAt.IsZero()
		}, hostWait, 5*time.Millisecond)

		m2 := newRegistryManager(t, dir, ManagerOptions{})
		assert.Equal(t, map[string]scanOutcome{info.ID: scanAdopted}, m2.scanRegistry())
		_, adopted, ok := m2.Get(info.ID)
		require.True(t, ok)
		assert.False(t, adopted.DetachedAt.Before(before.Add(-time.Second)), "detached when the server went away")
		require.Len(t, m2.RestoreCandidates(), 1)
	})
}
