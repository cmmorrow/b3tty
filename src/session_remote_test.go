package src

import (
	"net"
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

// dialRemote connects a RemoteSession to h and closes it when the test ends.
func dialRemote(t *testing.T, h *testHost) *RemoteSession {
	t.Helper()
	rs, hello, err := DialRemoteSession(h.socket)
	require.NoError(t, err)
	assert.Equal(t, "0badcafe", hello.ID)
	assert.Equal(t, "0badcafe", rs.ID())
	t.Cleanup(func() { _ = rs.Close() })
	return rs
}

func waitOutput(t *testing.T, c *collector, substr string) {
	t.Helper()
	require.Eventually(t, func() bool { return strings.Contains(c.String(), substr) },
		hostWait, 5*time.Millisecond, "output never contained %q", substr)
}

// bufferedOutput is what a local session has kept for replay so far.
func bufferedOutput(s *localSession) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf == nil {
		return ""
	}
	return string(s.buf.Bytes())
}

func TestRemoteSession(t *testing.T) {
	t.Run("attach returns the replay, then live output, with nothing repeated", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "echo earlymarker; exec cat")
		require.Eventually(t, func() bool { return strings.Contains(bufferedOutput(h.sess), "earlymarker") },
			hostWait, 5*time.Millisecond)
		rs := dialRemote(t, h)

		var out collector
		replay, err := rs.Attach(&out)
		require.NoError(t, err)
		assert.Contains(t, string(replay), "earlymarker")

		_, err = rs.Write([]byte("livemarker\n"))
		require.NoError(t, err)
		waitOutput(t, &out, "livemarker")
		all := string(replay) + out.String()
		assert.Equal(t, 1, strings.Count(all, "earlymarker"), "replayed output is not repeated live")
		assert.NotContains(t, out.String(), "earlymarker")
	})

	t.Run("input reaches the pty", func(t *testing.T) {
		h := startTestHost(t, SessionQuick, "cat")
		rs := dialRemote(t, h)
		var out collector
		_, err := rs.Attach(&out)
		require.NoError(t, err)
		_, err = rs.Write([]byte("inputmarker\n"))
		require.NoError(t, err)
		waitOutput(t, &out, "inputmarker")
	})

	t.Run("resize resizes the pty", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "cat")
		rs := dialRemote(t, h)
		require.NoError(t, rs.Resize(100, 40))
		c := dialHost(t, h.socket)
		require.Eventually(t, func() bool {
			r := c.hello(t)
			return r.Cols == 100 && r.Rows == 40
		}, hostWait, 10*time.Millisecond)
	})

	t.Run("detach stops output and the session keeps running", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "cat")
		rs := dialRemote(t, h)
		var first collector
		_, err := rs.Attach(&first)
		require.NoError(t, err)
		rs.Detach()
		c := dialHost(t, h.socket)
		require.Eventually(t, func() bool { return !c.hello(t).Attached }, hostWait, 10*time.Millisecond)

		_, err = rs.Write([]byte("detachedmarker\n"))
		require.NoError(t, err)
		require.Eventually(t, func() bool { return strings.Contains(bufferedOutput(h.sess), "detachedmarker") },
			hostWait, 5*time.Millisecond)
		assert.NotContains(t, first.String(), "detachedmarker")

		var second collector
		replay, err := rs.Attach(&second)
		require.NoError(t, err)
		assert.Contains(t, string(replay), "detachedmarker", "output while detached is kept for re-attach")
		select {
		case <-rs.Done():
			t.Fatal("detach ended the session")
		default:
		}
	})

	t.Run("re-attach on the same connection moves output to the new target", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "cat")
		rs := dialRemote(t, h)
		var a, b collector
		_, err := rs.Attach(&a)
		require.NoError(t, err)
		_, err = rs.Attach(&b)
		require.NoError(t, err)
		_, err = rs.Write([]byte("movedmarker\n"))
		require.NoError(t, err)
		waitOutput(t, &b, "movedmarker")
		assert.NotContains(t, a.String(), "movedmarker")
	})

	t.Run("kill ends the session with exit code -1", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "cat")
		rs := dialRemote(t, h)
		require.NoError(t, rs.Kill())
		waitDone(t, rs)
		assert.Equal(t, -1, rs.ExitCode())
		h.waitStopped(t)
		require.NoError(t, rs.Kill(), "killing an ended session is not an error")
	})

	t.Run("reports the shell's exit code", func(t *testing.T) {
		h := startTestHost(t, SessionPersistent, "/bin/sh")
		rs := dialRemote(t, h)
		assert.Equal(t, -1, rs.ExitCode(), "no exit code while running")
		_, err := rs.Write([]byte("exit 7\n"))
		require.NoError(t, err)
		waitDone(t, rs)
		assert.Equal(t, 7, rs.ExitCode())

		_, err = rs.Write([]byte("x"))
		assert.ErrorIs(t, err, os.ErrClosed)
		_, err = rs.Attach(&collector{})
		assert.ErrorIs(t, err, os.ErrClosed)
	})

	t.Run("an attach the host refuses returns its error", func(t *testing.T) {
		socket := filepath.Join(shortTempDir(t), "0badcafe.sock")
		ln, err := net.Listen("unix", socket)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go fakeSessionHost(ln, func(enc *SessionEncoder, msg SessionMessage) {
			if _, ok := msg.(AttachMsg); ok {
				_ = enc.Send(ErrorMsg{Message: "attach: nope"})
			}
		}, ProtocolVersion)
		rs, _, err := DialRemoteSession(socket)
		require.NoError(t, err)
		t.Cleanup(func() { _ = rs.Close() })
		_, err = rs.Attach(&collector{})
		assert.ErrorContains(t, err, "attach: nope")
	})

	t.Run("a host speaking another protocol version is a version mismatch", func(t *testing.T) {
		socket := filepath.Join(shortTempDir(t), "0badcafe.sock")
		ln, err := net.Listen("unix", socket)
		require.NoError(t, err)
		t.Cleanup(func() { _ = ln.Close() })
		go fakeSessionHost(ln, nil, ProtocolVersion+1)
		rs, hello, err := DialRemoteSession(socket)
		require.Error(t, err)
		assert.True(t, IsVersionMismatch(err))
		assert.Nil(t, rs)
		assert.Equal(t, 4242, hello.PID, "the old host's pid is still reported, so it can be killed")
	})

	t.Run("a missing socket is an error", func(t *testing.T) {
		_, _, err := DialRemoteSession(filepath.Join(shortTempDir(t), "gone.sock"))
		assert.Error(t, err)
	})
}

// fakeSessionHost accepts one connection, answers its hello with version, and
// passes every later message to handle.
func fakeSessionHost(ln net.Listener, handle func(*SessionEncoder, SessionMessage), version int) {
	conn, err := ln.Accept()
	if err != nil {
		return
	}
	defer conn.Close()
	enc, dec := NewSessionEncoder(conn), NewSessionDecoder(conn)
	for {
		msg, err := dec.Next()
		if err != nil {
			return
		}
		if _, ok := msg.(HelloMsg); ok {
			_ = enc.Send(HelloReplyMsg{Version: version, ID: "0badcafe", PID: 4242})
			continue
		}
		if handle != nil {
			handle(enc, msg)
		}
	}
}

// TestRemoteSessionHostDies kills a real host process mid-session.
func TestRemoteSessionHostDies(t *testing.T) {
	host, err := realHostSpawner(t)(SessionHostSpec{
		ID:      "dead0001",
		Mode:    SessionPersistent,
		Profile: profile.Profile{Shell: "cat"},
		Cols:    80,
		Rows:    24,
		Socket:  filepath.Join(shortTempDir(t), "dead0001.sock"),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = syscall.Kill(host.PID, syscall.SIGKILL); <-host.Exited })
	rs := newRemoteSession(host.Conn, host.Hello)
	var out collector
	_, err = rs.Attach(&out)
	require.NoError(t, err)
	_, err = rs.Write([]byte("alivemarker\n"))
	require.NoError(t, err)
	waitOutput(t, &out, "alivemarker")

	var logged string
	logged = captureLog(func() {
		require.NoError(t, syscall.Kill(host.PID, syscall.SIGKILL))
		waitDone(t, rs)
	})
	assert.Equal(t, -1, rs.ExitCode(), "a host that dies reports no exit code")
	assert.Contains(t, logged, "lost the connection to its host")
	_, err = rs.Write([]byte("x"))
	assert.ErrorIs(t, err, os.ErrClosed)
}
