package src

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/auth"
	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newRegistryManager returns a manager keeping its registry and sockets in
// dir, with in-process hosts unless opts says otherwise. When the test
// ends it kills what's left, then shuts down.
func newRegistryManager(t *testing.T, dir string, opts SessionManagerOptions) *SessionManager {
	t.Helper()
	if opts.Spawn == nil {
		opts.Spawn = spawnInProcessHost
	}
	if opts.PollInterval == 0 {
		opts.PollInterval = 10 * time.Millisecond
	}
	opts.RegistryDir = dir
	opts.SocketPath = func(id string) (string, error) { return filepath.Join(dir, id+".sock"), nil }
	opts.CommandSleep = func(time.Duration) {}
	m := NewSessionManager(opts)
	t.Cleanup(func() {
		for _, s := range m.List() {
			_ = m.Kill(s.ID)
		}
		m.Shutdown()
	})
	return m
}

func recordExists(dir, id string) bool {
	_, err := os.Stat(sessionRecordPath(dir, id))
	return err == nil
}

func waitRecordGone(t *testing.T, dir, id string) {
	t.Helper()
	require.Eventually(t, func() bool { return !recordExists(dir, id) }, hostWait, 10*time.Millisecond,
		"registry file of %s was not deleted", id)
}

// childProcess starts a long-running process to stand in for a host. Its
// done channel is closed once it has exited and been reaped.
func childProcess(t *testing.T) (pid int, done <-chan struct{}) {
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

// exitedPID returns the pid of a process that has exited and been reaped.
func exitedPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	require.NoError(t, cmd.Run())
	return cmd.Process.Pid
}

// hostWhileRunning is a HostProcess fake: the pid is the host until done.
func hostWhileRunning(done <-chan struct{}) func(int, string) hostProcessState {
	return func(int, string) hostProcessState {
		select {
		case <-done:
			return hostProcessGone
		default:
			return hostProcessHost
		}
	}
}

// staleSocket leaves a socket file at path that nothing listens on.
func staleSocket(t *testing.T, path string) {
	t.Helper()
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	ln.SetUnlinkOnClose(false)
	require.NoError(t, ln.Close())
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestSessionManagerRegistry(t *testing.T) {
	t.Run("writes a file for a new session and deletes it when the session is killed", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, SessionManagerOptions{})
		info, _, err := m.Create(catSession(SessionPersistent, ""))
		require.NoError(t, err)

		rec, err := readSessionRecord(sessionRecordPath(dir, info.ID))
		require.NoError(t, err)
		assert.Equal(t, SessionPersistent, rec.Mode)
		assert.Equal(t, info.Socket, rec.Socket)
		assert.Equal(t, info.PID, rec.PID)
		assert.Equal(t, info.CreatedAt.Unix(), rec.CreatedAt)

		require.NoError(t, m.Kill(info.ID))
		waitRecordGone(t, dir, info.ID)
	})

	t.Run("a quick session, which runs in the server, has no file", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, SessionManagerOptions{})
		info, _, err := m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err)
		assert.True(t, info.InProcess)
		assert.False(t, recordExists(dir, info.ID))
	})

	t.Run("an exited session is logged and its file deleted", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, SessionManagerOptions{})
		info, sess, err := m.Create(NewSessionOptions{
			Mode: SessionPersistent, Nickname: "builder", Profile: profile.Profile{Shell: "/bin/sh"}, Cols: 80, Rows: 24,
		})
		require.NoError(t, err)
		require.True(t, recordExists(dir, info.ID))

		logged := captureLog(func() {
			_, err := sess.Write([]byte("exit 3\n"))
			require.NoError(t, err)
			waitRecordGone(t, dir, info.ID)
		})
		assert.Contains(t, logged, "session "+info.ID+` "builder" (persistent) ended with exit code 3 at `)
		assert.Equal(t, 1, strings.Count(logged, "ended with exit code"), "one line per session")
	})

	t.Run("Shutdown keeps persistent sessions' files", func(t *testing.T) {
		dir := shortTempDir(t)
		m := newRegistryManager(t, dir, SessionManagerOptions{})
		persistent, _, err := m.Create(catSession(SessionPersistent, ""))
		require.NoError(t, err)
		t.Cleanup(func() { killHostAt(persistent.Socket) })

		m.Shutdown()
		assert.True(t, recordExists(dir, persistent.ID), "persistent file kept")
	})

	t.Run("a persistent session gets a token, which never reaches the host", func(t *testing.T) {
		dir := shortTempDir(t)
		var mu sync.Mutex
		var specs []string
		m := newRegistryManager(t, dir, SessionManagerOptions{
			Spawn: func(spec SessionHostSpec) (*SpawnedHost, error) {
				data, err := json.Marshal(spec)
				if err != nil {
					return nil, err
				}
				mu.Lock()
				specs = append(specs, string(data))
				mu.Unlock()
				return spawnInProcessHost(spec)
			},
		})
		p, _, err := m.Create(catSession(SessionPersistent, ""))
		require.NoError(t, err)
		q, _, err := m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err)

		rec, err := readSessionRecord(sessionRecordPath(dir, p.ID))
		require.NoError(t, err)
		require.Len(t, rec.Token, auth.TOKEN_LENGTH)
		token, ok := m.SessionToken(p.ID)
		require.True(t, ok)
		assert.Equal(t, rec.Token, token)

		_, ok = m.SessionToken(q.ID)
		assert.False(t, ok, "quick sessions have no token")

		mu.Lock()
		require.Len(t, specs, 1, "only the persistent session spawned a host")
		for _, s := range specs {
			assert.NotContains(t, s, token, "the token is not in the spawn spec")
		}
		mu.Unlock()

		assert.True(t, m.ValidSessionToken(p.ID, token))
		assert.False(t, m.ValidSessionToken(p.ID, token[:len(token)-1]+"!"))
		assert.False(t, m.ValidSessionToken(p.ID, ""))
		assert.False(t, m.ValidSessionToken(q.ID, ""), "an empty token never matches")
		assert.False(t, m.ValidSessionToken("ffffffff", token))
		assert.False(t, m.ValidSessionToken(q.ID, token), "a token is only valid for its own session")
	})

	t.Run("List reports attached and detached", func(t *testing.T) {
		m := newRegistryManager(t, shortTempDir(t), SessionManagerOptions{})
		info, _, err := m.Create(catSession(SessionPersistent, ""))
		require.NoError(t, err)
		assert.Equal(t, SessionDetached, info.State)
		_, err = m.Attach(info.ID, "c1", &syncBuffer{}, nil)
		require.NoError(t, err)
		_, got, _ := m.Get(info.ID)
		assert.Equal(t, SessionAttached, got.State)
		m.Detach(info.ID, "c1")
		assert.Equal(t, SessionDetached, m.List()[0].State)
	})

	t.Run("a failed record write fails a persistent session; a quick one has none", func(t *testing.T) {
		base := shortTempDir(t)
		notADir := filepath.Join(base, "file")
		require.NoError(t, os.WriteFile(notADir, nil, 0o600))
		m := newRegistryManager(t, base, SessionManagerOptions{})
		m.opts.RegistryDir = notADir

		_, _, err := m.Create(catSession(SessionPersistent, ""))
		assert.Error(t, err)
		assert.Empty(t, m.List(), "its host was ended")

		q, _, err := m.Create(catSession(SessionQuick, ""))
		require.NoError(t, err)
		_, _, ok := m.Get(q.ID)
		assert.True(t, ok)
	})
}

// killHostAt asks the host on socket, if any, to end its session.
func killHostAt(socket string) {
	rs, _, err := DialRemoteSession(socket)
	if err != nil {
		return
	}
	_ = rs.Kill()
	select {
	case <-rs.Done():
	case <-time.After(hostWait):
	}
	_ = rs.Close()
}

func TestScanRegistry(t *testing.T) {
	t.Run("adopts a persistent session that is still running", func(t *testing.T) {
		dir := shortTempDir(t)
		m1 := newRegistryManager(t, dir, SessionManagerOptions{})
		created, _, err := m1.Create(catSession(SessionPersistent, "keeper"))
		require.NoError(t, err)
		token, _ := m1.SessionToken(created.ID)
		m1.Shutdown()
		require.True(t, recordExists(dir, created.ID))

		m2 := newRegistryManager(t, dir, SessionManagerOptions{})
		assert.Equal(t, map[string]scanOutcome{created.ID: scanAdopted}, m2.scanRegistry())
		sess, info, ok := m2.Get(created.ID)
		require.True(t, ok)
		assert.Equal(t, "keeper", info.Nickname)
		assert.Equal(t, SessionPersistent, info.Mode)
		assert.Equal(t, SessionDetached, info.State)
		assert.Equal(t, created.Socket, info.Socket)
		assert.True(t, m2.ValidSessionToken(created.ID, token), "the token survives the restart")

		out := &syncBuffer{}
		_, err = m2.Attach(created.ID, "c1", out, nil)
		require.NoError(t, err)
		_, err = sess.Write([]byte("adopted\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(out.String(), "adopted") }, hostWait, 10*time.Millisecond)

		_, _, err = m2.Create(catSession(SessionQuick, "keeper"))
		assert.ErrorIs(t, err, ErrNicknameTaken, "an adopted nickname is taken")

		require.NoError(t, m2.Kill(created.ID))
		waitRecordGone(t, dir, created.ID)
	})

	t.Run("kills a quick session left over from the previous server", func(t *testing.T) {
		dir := shortTempDir(t)
		host, err := spawnInProcessHost(SessionHostSpec{
			ID: "0a1b2c3d", Mode: SessionQuick, Profile: profile.Profile{Shell: "cat"}, Cols: 80, Rows: 24,
			Socket: filepath.Join(dir, "0a1b2c3d.sock"),
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = host.Conn.Close() })
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionQuick, Socket: host.Socket, PID: host.PID, CreatedAt: 1,
		}))

		m := newRegistryManager(t, dir, SessionManagerOptions{})
		assert.Equal(t, scanQuickEnded, m.scanRegistry()["0a1b2c3d"])
		assert.False(t, recordExists(dir, "0a1b2c3d"))
		assert.Empty(t, m.List())
		select {
		case <-host.Exited:
		case <-time.After(hostWait):
			t.Fatal("the quick host was not ended")
		}
	})

	t.Run("lists a host speaking an old protocol as kill only", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionPersistent, Socket: filepath.Join(dir, "0a1b2c3d.sock"), PID: pid, CreatedAt: 1, Token: "tok",
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{
			Dial: func(string) (*RemoteSession, HelloReplyMsg, error) {
				return nil, HelloReplyMsg{Version: ProtocolVersion + 1, ID: "0a1b2c3d", PID: pid, Nickname: "old"},
					&VersionMismatchError{Got: ProtocolVersion + 1, Want: ProtocolVersion}
			},
			HostProcess: hostWhileRunning(done),
		})
		assert.Equal(t, scanOldVersion, m.scanRegistry()["0a1b2c3d"])
		sess, info, ok := m.Get("0a1b2c3d")
		require.True(t, ok)
		assert.Equal(t, SessionOldHost, info.State)
		assert.Equal(t, "old", info.Nickname)
		assert.True(t, m.ValidSessionToken("0a1b2c3d", "tok"))
		_, err := m.Attach("0a1b2c3d", "c1", &syncBuffer{}, nil)
		assert.ErrorIs(t, err, ErrSessionKillOnly)
		_, err = sess.Write([]byte("x"))
		assert.ErrorIs(t, err, ErrSessionKillOnly)

		logged := captureLog(func() {
			require.NoError(t, m.Kill("0a1b2c3d"))
			waitRemoved(t, m, "0a1b2c3d")
			waitRecordGone(t, dir, "0a1b2c3d")
		})
		<-done
		assert.Contains(t, logged, "ended with exit code unknown")
	})

	t.Run("lists a live host that doesn't answer as not responding", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		socket := filepath.Join(dir, "0a1b2c3d.sock")
		staleSocket(t, socket)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionPersistent, Socket: socket, PID: pid, CreatedAt: 1795414896, Token: "tok",
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{HostProcess: hostWhileRunning(done)})
		assert.Equal(t, scanNotResponding, m.scanRegistry()["0a1b2c3d"])
		_, info, ok := m.Get("0a1b2c3d")
		require.True(t, ok)
		assert.Equal(t, SessionNotResp, info.State)
		assert.Equal(t, pid, info.PID)
		assert.Equal(t, time.Unix(1795414896, 0), info.CreatedAt)
		assert.True(t, recordExists(dir, "0a1b2c3d"), "its file is kept")
		assert.True(t, fileExists(socket), "and its socket")

		require.NoError(t, m.Kill("0a1b2c3d"))
		<-done
		waitRemoved(t, m, "0a1b2c3d")
		waitRecordGone(t, dir, "0a1b2c3d")
		assert.False(t, fileExists(socket), "the dead host's socket is removed")
	})

	t.Run("Shutdown leaves kill-only hosts running", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionPersistent, Socket: filepath.Join(dir, "0a1b2c3d.sock"), PID: pid, CreatedAt: 1,
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{HostProcess: hostWhileRunning(done)})
		require.Equal(t, scanNotResponding, m.scanRegistry()["0a1b2c3d"])
		m.Shutdown()
		select {
		case <-done:
			t.Fatal("Shutdown killed a kill-only host")
		case <-time.After(50 * time.Millisecond):
		}
		assert.True(t, recordExists(dir, "0a1b2c3d"))
	})

	t.Run("kills an unresponsive quick host", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionQuick, Socket: filepath.Join(dir, "0a1b2c3d.sock"), PID: pid, CreatedAt: 1,
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{HostProcess: hostWhileRunning(done)})
		assert.Equal(t, scanQuickEnded, m.scanRegistry()["0a1b2c3d"])
		assert.False(t, recordExists(dir, "0a1b2c3d"))
		assert.Empty(t, m.List())
		select {
		case <-done:
		case <-time.After(hostWait):
			t.Fatal("the quick host was not killed")
		}
	})

	t.Run("deletes the file of a host that ended while the server was down", func(t *testing.T) {
		dir := shortTempDir(t)
		socket := filepath.Join(dir, "0a1b2c3d.sock")
		staleSocket(t, socket)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionPersistent, Socket: socket, PID: exitedPID(t), CreatedAt: 1,
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{})
		var res map[string]scanOutcome
		logged := captureLog(func() { res = m.scanRegistry() })
		assert.Equal(t, scanEndedWhenDown, res["0a1b2c3d"])
		assert.Contains(t, logged, "session 0a1b2c3d (persistent): ended while the server was down, exit code unknown")
		assert.False(t, recordExists(dir, "0a1b2c3d"))
		assert.False(t, fileExists(socket))
		assert.Empty(t, m.List())
	})

	t.Run("deletes the file when the pid is another process", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, SessionRecord{
			ID: "0a1b2c3d", Mode: SessionPersistent, Socket: filepath.Join(dir, "0a1b2c3d.sock"), PID: pid, CreatedAt: 1,
		}))
		m := newRegistryManager(t, dir, SessionManagerOptions{}) // the real check: sleep isn't a host
		assert.Equal(t, scanOtherProcess, m.scanRegistry()["0a1b2c3d"])
		assert.False(t, recordExists(dir, "0a1b2c3d"))
		assert.Empty(t, m.List())
		select {
		case <-done:
			t.Fatal("the other process was signalled")
		default:
		}
	})

	t.Run("removes leftover temp files and orphan sockets and skips bad files", func(t *testing.T) {
		dir := shortTempDir(t)
		tmp := filepath.Join(dir, sessionRecordTempPrefix+"0a1b2c3d-123")
		require.NoError(t, os.WriteFile(tmp, []byte("{"), 0o600))
		orphan := filepath.Join(dir, "deadbeef.sock")
		staleSocket(t, orphan)
		badSock := filepath.Join(dir, "0badf00d.sock")
		staleSocket(t, badSock)
		bad := sessionRecordPath(dir, "0badf00d")
		require.NoError(t, os.WriteFile(bad, []byte("{not json"), 0o600))
		newer := sessionRecordPath(dir, "0eeeeeee")
		require.NoError(t, os.WriteFile(newer, []byte(`{"version":9}`), 0o600))
		other := filepath.Join(dir, "notes.txt")
		require.NoError(t, os.WriteFile(other, nil, 0o600))

		m := newRegistryManager(t, dir, SessionManagerOptions{})
		var res map[string]scanOutcome
		logged := captureLog(func() { res = m.scanRegistry() })
		assert.Equal(t, map[string]scanOutcome{"0badf00d": scanSkipped, "0eeeeeee": scanSkipped}, res)
		assert.Contains(t, logged, bad)
		assert.Contains(t, logged, "unknown session record version 9")
		assert.False(t, fileExists(tmp), "temp file removed")
		assert.False(t, fileExists(orphan), "orphan socket removed")
		assert.True(t, fileExists(badSock), "a socket with a (bad) registry file is kept")
		assert.True(t, fileExists(bad), "bad files are left alone")
		assert.True(t, fileExists(newer))
		assert.True(t, fileExists(other))
		assert.Empty(t, m.List())
	})

	t.Run("does nothing without a registry", func(t *testing.T) {
		m := newTestManager(t, spawnInProcessHost)
		assert.Empty(t, m.scanRegistry())
		dir := filepath.Join(shortTempDir(t), "missing")
		m2 := newRegistryManager(t, dir, SessionManagerOptions{})
		assert.Empty(t, m2.scanRegistry())
		assert.False(t, fileExists(dir), "the scan doesn't create the directory")
	})
}

func TestCheckHostProcess(t *testing.T) {
	pid, _ := childProcess(t)
	args := func(a ...string) func(int) ([]string, error) {
		return func(int) ([]string, error) { return a, nil }
	}
	assert.Equal(t, hostProcessHost, checkHostProcessWith(args("/usr/local/bin/b3tty", "session-host", "--id", "0a1b2c3d"), pid, "0a1b2c3d"))
	assert.Equal(t, hostProcessHost, checkHostProcessWith(args("b3tty", "session-host", "--id=0a1b2c3d"), pid, "0a1b2c3d"))
	assert.Equal(t, hostProcessOther, checkHostProcessWith(args("b3tty", "session-host", "--id", "ffffffff"), pid, "0a1b2c3d"), "another session's host")
	assert.Equal(t, hostProcessOther, checkHostProcessWith(args("b3tty", "start", "--id", "0a1b2c3d"), pid, "0a1b2c3d"))
	assert.Equal(t, hostProcessOther, checkHostProcessWith(args("vim"), pid, "0a1b2c3d"))
	assert.Equal(t, hostProcessHost, checkHostProcessWith(func(int) ([]string, error) { return nil, errors.New("no") }, pid, "0a1b2c3d"),
		"unreadable arguments are assumed to be the host")
	assert.Equal(t, hostProcessGone, checkHostProcessWith(args("b3tty", "session-host", "--id", "0a1b2c3d"), exitedPID(t), "0a1b2c3d"))
	assert.Equal(t, hostProcessGone, checkHostProcess(0, "0a1b2c3d"))

	// The real argument reader.
	assert.Equal(t, hostProcessOther, checkHostProcess(pid, "0a1b2c3d"), "sleep is not a host")
	assert.Equal(t, hostProcessOther, checkHostProcess(os.Getpid(), "0a1b2c3d"), "nor is this test")
	got, err := processArgs(pid)
	require.NoError(t, err)
	assert.Equal(t, []string{"sleep", "60"}, got)

	assert.True(t, processAlive(os.Getpid()))
	assert.False(t, processAlive(exitedPID(t)))
	assert.True(t, processAlive(1), "another user's process is alive")
}

func TestSessionHostArgID(t *testing.T) {
	cases := []struct {
		args []string
		id   string
		ok   bool
	}{
		{[]string{"b3tty", "session-host", "--id", "0a1b2c3d"}, "0a1b2c3d", true},
		{[]string{"b3tty", "session-host", "--id=0a1b2c3d"}, "0a1b2c3d", true},
		{[]string{"b3tty", "session-host"}, "", false},
		{[]string{"b3tty", "session-host", "--id"}, "", false},
		{[]string{"b3tty", "--id", "0a1b2c3d", "session-host"}, "", false},
		{[]string{"b3tty", "start"}, "", false},
		{nil, "", false},
	}
	for _, c := range cases {
		id, ok := sessionHostArgID(c.args)
		assert.Equal(t, c.id, id, "%v", c.args)
		assert.Equal(t, c.ok, ok, "%v", c.args)
	}
}

// TestScanRegistryRealHost restarts the "server" around a real host
// process: the test binary, which TestMain turns into one.
func TestScanRegistryRealHost(t *testing.T) {
	dir := shortTempDir(t)
	m1 := newRegistryManager(t, dir, SessionManagerOptions{Spawn: realHostSpawner(t)})
	info, sess, err := m1.Create(NewSessionOptions{
		Mode: SessionPersistent, Nickname: "survivor", ProfileName: "default",
		Profile: profile.Profile{Shell: "/bin/sh"}, Cols: 80, Rows: 24,
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		if !processGone(info.PID) {
			_ = syscall.Kill(info.PID, syscall.SIGKILL)
		}
	})
	assert.Equal(t, hostProcessHost, checkHostProcess(info.PID, info.ID), "the real check knows a real host")

	before := &syncBuffer{}
	_, err = m1.Attach(info.ID, "tab1", before, nil)
	require.NoError(t, err)
	_, err = sess.Write([]byte("echo before-$((40+2))\n"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(before.String(), "before-42") }, hostWait, 10*time.Millisecond)

	// The server stops; the persistent host keeps running.
	m1.Shutdown()
	require.False(t, processGone(info.PID))
	require.True(t, recordExists(dir, info.ID))

	m2 := newRegistryManager(t, dir, SessionManagerOptions{Spawn: realHostSpawner(t)})
	require.Equal(t, map[string]scanOutcome{info.ID: scanAdopted}, m2.scanRegistry())
	sess2, got, ok := m2.Get(info.ID)
	require.True(t, ok)
	assert.Equal(t, "survivor", got.Nickname)
	assert.Equal(t, info.PID, got.PID)
	assert.Equal(t, SessionDetached, got.State)

	after := &syncBuffer{}
	replay, err := m2.Attach(info.ID, "tab2", after, nil)
	require.NoError(t, err)
	assert.Contains(t, string(replay), "before-42", "the replay has the output from before the restart")
	_, err = sess2.Write([]byte("echo after-$((2+3))\n"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(after.String(), "after-5") }, hostWait, 10*time.Millisecond)

	require.NoError(t, m2.Kill(info.ID))
	waitRecordGone(t, dir, info.ID)
	require.Eventually(t, func() bool { return processGone(info.PID) }, hostWait, 10*time.Millisecond)
}
