package session

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testRegistryOps is registryOps on dir with short waits. Unless the test
// replaces them, pids are judged by check and never signalled.
func testRegistryOps(t *testing.T, dir string, check func(int, string) HostProcessState) registryOps {
	t.Helper()
	o := newRegistryOps(dir)
	o.hostProcess = check
	o.signal = func(pid int, sig syscall.Signal) error {
		t.Errorf("signalled pid %d with %v", pid, sig)
		return nil
	}
	o.poll = 5 * time.Millisecond
	o.termGrace = 100 * time.Millisecond
	o.killWait = hostWait
	return o
}

// neverHost is a HostProcess fake for an in-process host, whose pid is the
// test's own: it must never be judged a host, or signalled.
func neverHost(int, string) HostProcessState { return HostProcessOther }

// signals records the signals sent through a registryOps, passing them on
// to the real pid unless the signal is in ignore.
type signals struct {
	mu     sync.Mutex
	sent   []syscall.Signal
	ignore map[syscall.Signal]bool
}

func (s *signals) send(pid int, sig syscall.Signal) error {
	s.mu.Lock()
	s.sent = append(s.sent, sig)
	s.mu.Unlock()
	if s.ignore[sig] {
		return nil
	}
	return syscall.Kill(pid, sig)
}

func (s *signals) got() []syscall.Signal {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]syscall.Signal(nil), s.sent...)
}

// persistentInProcessHost starts an in-process persistent host for id in
// dir and writes its registry file, as a server would have.
func persistentInProcessHost(t *testing.T, dir, id, nickname string) *SpawnedHost {
	t.Helper()
	host, err := spawnInProcessHost(HostSpec{
		ID: id, Mode: ModePersistent, Nickname: nickname, ProfileName: "default",
		Profile: profile.Profile{Shell: "cat"}, Cols: 100, Rows: 30, Socket: filepath.Join(dir, id+".sock"),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = host.Conn.Close()
		rs, _, err := dialRemoteSession(host.Socket, time.Second)
		if err == nil {
			_ = rs.Kill()
			<-rs.Done()
		}
		<-host.Exited
	})
	// The server that spawned it is gone.
	_ = host.Conn.Close()
	require.NoError(t, writeSessionRecord(dir, Record{
		ID: id, Mode: ModePersistent, Socket: host.Socket, PID: host.PID, CreatedAt: host.Hello.CreatedAt.Unix(), Token: "tok-" + id,
	}))
	return host
}

func TestListRegistrySessions(t *testing.T) {
	dir := shortTempDir(t)
	persistentInProcessHost(t, dir, "0000000a", "live")

	hungPID, hungDone := childProcess(t)
	staleSocket(t, filepath.Join(dir, "0000000b.sock"))
	require.NoError(t, writeSessionRecord(dir, Record{
		ID: "0000000b", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000b.sock"), PID: hungPID, CreatedAt: 2,
	}))
	gonePID := exitedPID(t)
	staleSocket(t, filepath.Join(dir, "0000000c.sock"))
	require.NoError(t, writeSessionRecord(dir, Record{
		ID: "0000000c", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000c.sock"), PID: gonePID, CreatedAt: 3,
	}))
	oldPID, _ := childProcess(t)
	require.NoError(t, writeSessionRecord(dir, Record{
		ID: "0000000d", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000d.sock"), PID: oldPID, CreatedAt: 1,
	}))

	o := testRegistryOps(t, dir, func(pid int, id string) HostProcessState {
		switch pid {
		case hungPID:
			return hostWhileRunning(hungDone)(pid, id)
		case oldPID:
			return HostProcessHost
		}
		return checkHostProcess(pid, id)
	})
	realDial := o.dial
	o.dial = func(socket string) (*Remote, HelloReplyMsg, error) {
		if socket == filepath.Join(dir, "0000000d.sock") {
			return nil, HelloReplyMsg{Version: ProtocolVersion + 1, ID: "0000000d", PID: oldPID, Nickname: "old"},
				&VersionMismatchError{Got: ProtocolVersion + 1, Want: ProtocolVersion}
		}
		return realDial(socket)
	}

	list, skipped, err := o.list()
	require.NoError(t, err)
	assert.Empty(t, skipped)
	require.Len(t, list, 3, "the gone host is left out")
	byID := map[string]JSON{}
	for _, s := range list {
		byID[s.ID] = s
	}
	assert.Equal(t, []string{"0000000d", "0000000b", "0000000a"}, []string{list[0].ID, list[1].ID, list[2].ID}, "oldest first")

	live := byID["0000000a"]
	assert.Equal(t, "live", live.Nickname)
	assert.Equal(t, ModePersistent, live.Mode)
	assert.Equal(t, "default", live.Profile)
	assert.Equal(t, StateDetached, live.State)
	assert.False(t, live.Attached)
	assert.Equal(t, uint16(100), live.Cols)
	assert.Equal(t, uint16(30), live.Rows)

	assert.Equal(t, StateNotResponding, byID["0000000b"].State)
	assert.Equal(t, time.Unix(2, 0).UTC(), byID["0000000b"].Created)
	assert.Equal(t, StateOldHost, byID["0000000d"].State)
	assert.Equal(t, "old", byID["0000000d"].Nickname)

	for _, id := range []string{"0000000a", "0000000b", "0000000c", "0000000d"} {
		assert.True(t, recordExists(dir, id), "listing deletes nothing: %s", id)
	}
	assert.True(t, fileExists(filepath.Join(dir, "0000000c.sock")))

	t.Run("an unreadable file is reported and left alone", func(t *testing.T) {
		dir := shortTempDir(t)
		require.NoError(t, writeSessionRecord(dir, Record{ID: "0000000e", Mode: ModePersistent, Socket: "/x.sock", PID: 1}))
		bad := sessionRecordPath(dir, "0000000f")
		require.NoError(t, os.WriteFile(bad, []byte(`{"version":99}`), 0o600))
		list, skipped, err := testRegistryOps(t, dir, func(int, string) HostProcessState { return HostProcessGone }).list()
		require.NoError(t, err)
		assert.Empty(t, list)
		require.Len(t, skipped, 1)
		assert.ErrorIs(t, skipped[0], ErrUnknownRecordVersion)
		assert.True(t, fileExists(bad))
	})

	t.Run("no registry directory is an empty list", func(t *testing.T) {
		list, skipped, err := ListRegistry(filepath.Join(shortTempDir(t), "missing"))
		require.NoError(t, err)
		assert.Empty(t, list)
		assert.Empty(t, skipped)
	})
}

func TestKillRegistrySession(t *testing.T) {
	t.Run("kills a live host by nickname and reports its exit code", func(t *testing.T) {
		dir := shortTempDir(t)
		host := persistentInProcessHost(t, dir, "0000000a", "live")
		res, err := testRegistryOps(t, dir, neverHost).kill("live")
		require.NoError(t, err)
		assert.Equal(t, "0000000a", res.ID)
		assert.Equal(t, "live", res.Nickname)
		assert.True(t, res.Ended)
		assert.False(t, res.AlreadyGone)
		require.NotNil(t, res.ExitCode)
		assert.Equal(t, -1, *res.ExitCode, "cat was killed by a signal")
		select {
		case <-host.Exited:
		case <-time.After(hostWait):
			t.Fatal("the host did not exit")
		}
		assert.False(t, recordExists(dir, "0000000a"))
		assert.False(t, fileExists(host.Socket))
	})

	t.Run("a host that is gone only has its files removed", func(t *testing.T) {
		dir := shortTempDir(t)
		socket := filepath.Join(dir, "0000000c.sock")
		staleSocket(t, socket)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000c", Mode: ModePersistent, Socket: socket, PID: exitedPID(t), CreatedAt: 1,
		}))
		res, err := testRegistryOps(t, dir, checkHostProcess).kill("0000000c")
		require.NoError(t, err)
		assert.True(t, res.Ended)
		assert.True(t, res.AlreadyGone)
		assert.Nil(t, res.ExitCode)
		assert.False(t, recordExists(dir, "0000000c"))
		assert.False(t, fileExists(socket))
	})

	t.Run("a pid reused by another process is never signalled", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000c", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000c.sock"), PID: pid, CreatedAt: 1,
		}))
		// The real check: `sleep 60` is not a session host.
		res, err := testRegistryOps(t, dir, checkHostProcess).kill("0000000c")
		require.NoError(t, err)
		assert.True(t, res.AlreadyGone)
		assert.False(t, recordExists(dir, "0000000c"))
		select {
		case <-done:
			t.Fatal("the other process was killed")
		default:
		}
	})

	t.Run("a host that doesn't answer gets SIGTERM", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		socket := filepath.Join(dir, "0000000b.sock")
		staleSocket(t, socket)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000b", Mode: ModePersistent, Socket: socket, PID: pid, CreatedAt: 1,
		}))
		o := testRegistryOps(t, dir, hostWhileRunning(done))
		sig := &signals{}
		o.signal = sig.send
		res, err := o.kill("0000000b")
		require.NoError(t, err)
		assert.True(t, res.Ended)
		assert.False(t, res.AlreadyGone)
		assert.Nil(t, res.ExitCode)
		assert.Equal(t, []syscall.Signal{syscall.SIGTERM}, sig.got())
		assert.False(t, recordExists(dir, "0000000b"))
		assert.False(t, fileExists(socket))
	})

	t.Run("then SIGKILL when SIGTERM doesn't end it", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000b", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000b.sock"), PID: pid, CreatedAt: 1,
		}))
		o := testRegistryOps(t, dir, hostWhileRunning(done))
		sig := &signals{ignore: map[syscall.Signal]bool{syscall.SIGTERM: true}}
		o.signal = sig.send
		res, err := o.kill("0000000b")
		require.NoError(t, err)
		assert.True(t, res.Ended)
		assert.Equal(t, []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}, sig.got())
		assert.False(t, recordExists(dir, "0000000b"))
	})

	t.Run("a host that survives SIGKILL keeps its file", func(t *testing.T) {
		dir := shortTempDir(t)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000b", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000b.sock"), PID: 424242, CreatedAt: 1,
		}))
		o := testRegistryOps(t, dir, func(int, string) HostProcessState { return HostProcessHost })
		o.killWait = 50 * time.Millisecond
		o.signal = func(int, syscall.Signal) error { return nil }
		_, err := o.kill("0000000b")
		assert.ErrorContains(t, err, "did not exit after SIGKILL")
		assert.True(t, recordExists(dir, "0000000b"))
	})

	t.Run("a host speaking an old protocol is killed by pid", func(t *testing.T) {
		dir := shortTempDir(t)
		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000d", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000d.sock"), PID: pid, CreatedAt: 1,
		}))
		o := testRegistryOps(t, dir, hostWhileRunning(done))
		o.dial = func(string) (*Remote, HelloReplyMsg, error) {
			return nil, HelloReplyMsg{Version: ProtocolVersion + 1, ID: "0000000d", PID: pid, Nickname: "old"},
				&VersionMismatchError{Got: ProtocolVersion + 1, Want: ProtocolVersion}
		}
		sig := &signals{}
		o.signal = sig.send
		res, err := o.kill("old")
		require.NoError(t, err, "found by its nickname")
		assert.Equal(t, "old", res.Nickname)
		assert.True(t, res.Ended)
		assert.Nil(t, res.ExitCode)
		assert.Equal(t, []syscall.Signal{syscall.SIGTERM}, sig.got())
		assert.False(t, recordExists(dir, "0000000d"))
	})

	t.Run("an unknown name is an error", func(t *testing.T) {
		dir := shortTempDir(t)
		persistentInProcessHost(t, dir, "0000000a", "live")
		o := testRegistryOps(t, dir, neverHost)
		for _, name := range []string{"0000000f", "nobody", ""} {
			_, err := o.kill(name)
			assert.ErrorIs(t, err, ErrNotFound, "%q", name)
		}
		assert.True(t, recordExists(dir, "0000000a"))

		pid, done := childProcess(t)
		require.NoError(t, writeSessionRecord(dir, Record{
			ID: "0000000b", Mode: ModePersistent, Socket: filepath.Join(dir, "0000000b.sock"), PID: pid, CreatedAt: 1,
		}))
		o.hostProcess = hostWhileRunning(done)
		_, err := o.kill("nobody")
		assert.ErrorContains(t, err, "can only be named by its id", "a host that doesn't answer may have that nickname")
	})
}

// TestKillRegistrySessionRealHost kills real host processes (the test
// binary, which TestMain turns into one) with no server: one that answers,
// and one stopped with SIGSTOP, so it doesn't.
func TestKillRegistrySessionRealHost(t *testing.T) {
	dir := shortTempDir(t)
	m := newRegistryManager(t, dir, ManagerOptions{Spawn: realHostSpawner(t)})
	var infos []Info
	for _, nick := range []string{"answers", "stopped"} {
		info, _, err := m.Create(CreateOptions{
			Mode: ModePersistent, Nickname: nick, ProfileName: "default",
			Profile: profile.Profile{Shell: "/bin/sh"}, Cols: 80, Rows: 24,
		})
		require.NoError(t, err)
		t.Cleanup(func() {
			if !processGone(info.PID) {
				_ = syscall.Kill(info.PID, syscall.SIGKILL)
			}
		})
		infos = append(infos, info)
	}
	// The server stops; the persistent hosts keep running.
	m.Shutdown()

	list, skipped, err := ListRegistry(dir)
	require.NoError(t, err)
	assert.Empty(t, skipped)
	require.Len(t, list, 2)
	assert.Equal(t, StateDetached, list[0].State)

	res, err := KillFromRegistry(dir, "answers")
	require.NoError(t, err)
	assert.True(t, res.Ended)
	require.NotNil(t, res.ExitCode)
	assert.Equal(t, -1, *res.ExitCode)
	assert.False(t, recordExists(dir, infos[0].ID))
	require.Eventually(t, func() bool { return processGone(infos[0].PID) }, hostWait, 10*time.Millisecond)

	stopped := infos[1]
	require.NoError(t, syscall.Kill(stopped.PID, syscall.SIGSTOP))
	o := newRegistryOps(dir)
	o.termGrace = 200 * time.Millisecond
	// The stopped host never answers, so list and kill each wait out the
	// hello timeout: keep it short rather than SCAN_HELLO_TIMEOUT.
	o.dial = func(socket string) (*Remote, HelloReplyMsg, error) {
		return dialRemoteSession(socket, 200*time.Millisecond)
	}
	list, _, err = o.list()
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.Equal(t, StateNotResponding, list[0].State)

	res, err = o.kill(stopped.ID)
	require.NoError(t, err)
	assert.True(t, res.Ended)
	assert.Nil(t, res.ExitCode)
	assert.False(t, recordExists(dir, stopped.ID))
	assert.False(t, fileExists(stopped.Socket))
	require.Eventually(t, func() bool { return processGone(stopped.PID) }, hostWait, 10*time.Millisecond)
}
