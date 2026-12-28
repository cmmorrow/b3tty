package src

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/cmmorrow/b3tty/src/session"
	"github.com/cmmorrow/b3tty/src/session/sessiontest"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

// newWSTestServer starts a real HTTP server exposing only ts.terminalHandler
// at /ws and returns the ws:// URL to dial, carrying ts.Token so the dial is
// authorized (see withToken to dial with a different or missing token). The
// server is closed automatically when the test ends.
func newWSTestServer(t *testing.T, ts *TerminalServer) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", ts.terminalHandler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return withToken(t, "ws"+strings.TrimPrefix(server.URL, "http")+"/ws", ts.Token)
}

// withToken returns wsURL with its token query parameter set to token, or
// removed when token is empty.
func withToken(t *testing.T, wsURL, token string) string {
	t.Helper()
	u, err := url.Parse(wsURL)
	require.NoError(t, err)
	q := u.Query()
	if token == "" {
		q.Del("token")
	} else {
		q.Set("token", token)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// dialAndRead dials wsURL, optionally with the given request header (e.g. to
// set a custom Origin), and — on success — starts a single background
// goroutine that continuously reads messages and publishes their payloads on
// the returned channel until the connection errors or closes, at which point
// the channel is closed. This matches gorilla/websocket's contract that
// ReadMessage must be driven by exactly one goroutine and that any error it
// returns (including a deadline timeout) is permanent: callers must never
// call ReadMessage again afterward, so all reading is centralized here
// instead of polled with short per-call deadlines. The connection is closed
// automatically when the test ends.
func dialAndRead(t *testing.T, wsURL string, header http.Header) (*websocket.Conn, <-chan []byte, *http.Response, error) {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		return nil, nil, resp, err
	}
	t.Cleanup(func() { conn.Close() })

	ch := make(chan []byte, 64)
	go func() {
		defer close(ch)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			ch <- data
		}
	}()
	return conn, ch, resp, nil
}

// readUntilContains accumulates payloads from ch until the accumulated text
// contains want, the channel closes, or timeout elapses — whichever comes
// first — and returns whatever was accumulated. Callers can assert on
// partial output or on the absence of a substring.
func readUntilContains(ch <-chan []byte, want string, timeout time.Duration) string {
	var out strings.Builder
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case data, ok := <-ch:
			if !ok {
				return out.String()
			}
			out.Write(data)
			if strings.Contains(out.String(), want) {
				return out.String()
			}
		case <-deadline.C:
			return out.String()
		}
	}
}

// newCatTestServer returns a TerminalServer whose default profile runs `cat`
// under the pty instead of an interactive shell — cat echoes back whatever
// it reads, making output deterministic and dependency-free for assertions.
func newCatTestServer() *TerminalServer {
	ts := newTestTerminalServer()
	ts.Profiles["default"] = profile.Profile{Shell: "cat"}
	return ts
}

// ---------------------------------------------------------------------------
// terminalHandler
// ---------------------------------------------------------------------------

func TestTerminalHandler(t *testing.T) {
	t.Run("echoes typed input back over the websocket", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("marco\n")))
		out := readUntilContains(ch, "marco", 2*time.Second)
		assert.Contains(t, out, "marco")
	})

	t.Run("resize message is not leaked into the pty as literal input", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		resizeMsg := `{"type":"resize","cols":100,"rows":40}`
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(resizeMsg)))
		// terminalHandler processes messages in order and cat echoes in
		// order, so had the resize leaked into the pty it would be echoed
		// before "marco". Reading up to "marco" therefore proves the resize
		// was not written, without waiting out a fixed silence window — and
		// also that the connection is still usable afterward.
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("marco\n")))
		out := readUntilContains(ch, "marco", 2*time.Second)
		assert.Contains(t, out, "marco")
		assert.NotContains(t, out, `"type":"resize"`, "resize message must not be echoed as literal pty input")
	})

	t.Run("resize to a zero dimension is ignored but the connection stays usable", func(t *testing.T) {
		// terminalHandler logs "ignoring resize to invalid dimensions" for
		// this case (see parseResizeMessage/terminalHandler), but that log
		// call happens on the server's goroutine with no synchronization
		// this test could safely observe without racing captureLog's shared
		// buffer, so this test only asserts the resulting behavior: the
		// message is dropped rather than applied or written to the pty, and
		// the connection keeps working afterward.
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":0,"rows":24}`)))
		// Same ordering argument as the test above: a leaked resize would be
		// echoed before "marco".
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("marco\n")))
		out := readUntilContains(ch, "marco", 2*time.Second)
		assert.Contains(t, out, "marco", "connection must still accept input after an ignored resize")
		assert.NotContains(t, out, `"type":"resize"`, "an ignored resize must not be echoed as literal pty input")
	})

	t.Run("a non-resize JSON text message is written directly to the pty", func(t *testing.T) {
		// parseResizeMessage only special-cases {"type":"resize",...}; any
		// other text message — including JSON that merely resembles a
		// control message — falls through to being written to the pty as
		// literal keystrokes. This documents that existing behavior.
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		msg := `{"type":"ping"}` + "\n"
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(msg)))
		out := readUntilContains(ch, `"type":"ping"`, 2*time.Second)
		assert.Contains(t, out, `"type":"ping"`)
	})

	t.Run("malformed JSON text message is written directly to the pty", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		msg := "{not valid json\n"
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte(msg)))
		out := readUntilContains(ch, "not valid json", 2*time.Second)
		assert.Contains(t, out, "not valid json")
	})

	t.Run("client disconnect cleans up ts.WSClients", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		conn, _, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		// Wait for the server to register the connection.
		require.Eventually(t, func() bool {
			ts.WSClientsMu.Lock()
			defer ts.WSClientsMu.Unlock()
			return len(ts.WSClients) == 1
		}, 2*time.Second, 20*time.Millisecond, "connection was never registered in ts.WSClients")

		require.NoError(t, conn.Close())

		require.Eventually(t, func() bool {
			ts.WSClientsMu.Lock()
			defer ts.WSClientsMu.Unlock()
			return len(ts.WSClients) == 0
		}, 2*time.Second, 20*time.Millisecond, "ts.WSClients was not cleaned up after the client disconnected")
	})

	t.Run("profile commands are written to the pty after connecting", func(t *testing.T) {
		ts := newTestTerminalServer()
		ts.Profiles["default"] = profile.Profile{Shell: "cat", Commands: []string{"echo readymarker"}}
		wsURL := newWSTestServer(t, ts)
		_, ch, _, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)

		// newTestTerminalServer stubs CommandSleep with a no-op, so the
		// command is written without terminalHandler's real startup delay.
		out := readUntilContains(ch, "readymarker", 2*time.Second)
		assert.Contains(t, out, "echo readymarker")
	})

	t.Run("upgrade without a token is rejected with 403 and logged", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := withToken(t, newWSTestServer(t, ts), "")
		var (
			resp *http.Response
			err  error
		)
		logged := captureLog(func() { _, _, resp, err = dialAndRead(t, wsURL, nil) })
		require.Error(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Contains(t, logged, "invalid or missing token")
		assert.Empty(t, ts.WSClients, "a rejected request must never register a session")
	})

	t.Run("upgrade with a wrong token is rejected with 403", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := withToken(t, newWSTestServer(t, ts), "wrong-token")
		var (
			resp *http.Response
			err  error
		)
		logged := captureLog(func() { _, _, resp, err = dialAndRead(t, wsURL, nil) })
		require.Error(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.NotContains(t, logged, "wrong-token", "the token must never be logged")
	})

	t.Run("no-auth mode accepts an upgrade without a token", func(t *testing.T) {
		ts := newCatTestServer()
		ts.Token = ""
		wsURL := newWSTestServer(t, ts)
		_, _, resp, err := dialAndRead(t, wsURL, nil)
		require.NoError(t, err)
		assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	})

	t.Run("cross-origin upgrade request is rejected", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		_, _, resp, err := dialAndRead(t, wsURL, http.Header{"Origin": {"http://evil.example.com"}})
		require.Error(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
	})

	t.Run("same-origin upgrade request is accepted", func(t *testing.T) {
		ts := newCatTestServer()
		wsURL := newWSTestServer(t, ts)
		httpURL := "http" + strings.TrimPrefix(wsURL, "ws")
		origin := httpURL[:strings.LastIndex(httpURL, "/ws")]
		_, _, resp, err := dialAndRead(t, wsURL, http.Header{"Origin": {origin}})
		require.NoError(t, err)
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusSwitchingProtocols, resp.StatusCode)
	})
}

// ---------------------------------------------------------------------------
// logFirstSessionTiming
// ---------------------------------------------------------------------------

// Tested directly against the method rather than through a real WebSocket +
// pty session: terminalHandler's two goroutines don't have a clean
// happens-before relationship with each other on every shutdown path (see
// the "resize to a zero dimension" test above), so asserting on captured log
// content from a real session could still race a lingering goroutine from a
// prior test calling Debugf. Calling the method directly is synchronous and
// deterministic, and it's the only piece of logic this feature adds;
// terminalHandler's one-line call site is straightforward to verify by
// inspection.
func TestLogFirstSessionTiming(t *testing.T) {
	t.Run("logs elapsed time since StartTime when debug mode is on", func(t *testing.T) {
		logger.SetDebug(true)
		defer logger.SetDebug(false)

		ts := newTestTerminalServer()
		ts.StartTime = time.Now().Add(-250 * time.Millisecond)

		logged := captureLog(func() { ts.logFirstSessionTiming() })

		assert.Regexp(t, `time from server start to websocket\+pty established: 2[0-9][0-9]ms`, logged)
	})

	t.Run("logs nothing when debug mode is off", func(t *testing.T) {
		ts := newTestTerminalServer()
		ts.StartTime = time.Now().Add(-250 * time.Millisecond)

		logged := captureLog(func() { ts.logFirstSessionTiming() })

		// Not assert.Empty: the log is shared, so a session an earlier test
		// left shutting down can still write to it.
		assert.NotContains(t, logged, "websocket+pty established")
	})

	t.Run("logs only once even when called multiple times", func(t *testing.T) {
		logger.SetDebug(true)
		defer logger.SetDebug(false)

		ts := newTestTerminalServer()
		ts.StartTime = time.Now()

		logged := captureLog(func() {
			ts.logFirstSessionTiming()
			ts.logFirstSessionTiming()
			ts.logFirstSessionTiming()
		})

		assert.Equal(t, 1, strings.Count(logged, "websocket+pty established"))
	})
}

// ---------------------------------------------------------------------------
// End to end, with a real session host process
// ---------------------------------------------------------------------------

func TestTerminalHandlerRealHost(t *testing.T) {
	ts := newTestTerminalServer()
	ts.Profiles["default"] = profile.Profile{Shell: "/bin/sh"}
	ts.Client.DefaultSession = SESSION_MODE_NEW
	ts.Sessions = sessiontest.NewTestManager(t, sessiontest.RealHostSpawner(t))
	wsURL := newWSTestServer(t, ts)
	conn, ch, _, err := dialAndRead(t, wsURL, nil)
	require.NoError(t, err)

	require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("echo e2e-$((40+2))\n")))
	out := readUntilContains(ch, "e2e-42", sessiontest.HostWait)
	require.Contains(t, out, "e2e-42")

	list := ts.Sessions.List()
	require.Len(t, list, 1)
	assert.Equal(t, session.ModePersistent, list[0].Mode)
	assert.False(t, list[0].InProcess)
	pid := list[0].PID
	require.NotEqual(t, os.Getpid(), pid, "the shell runs in a host process")
	assert.False(t, sessiontest.ProcessGone(pid))

	// Closing the tab only detaches; ending the session ends its host.
	require.NoError(t, conn.Close())
	require.Eventually(t, func() bool {
		l := ts.Sessions.List()
		return len(l) == 1 && l[0].State == session.StateDetached
	}, sessiontest.HostWait, 10*time.Millisecond, "closing the WebSocket detaches")
	assert.False(t, sessiontest.ProcessGone(pid))
	require.NoError(t, ts.Sessions.Kill(list[0].ID))
	require.Eventually(t, func() bool { return sessiontest.ProcessGone(pid) }, sessiontest.HostWait, 10*time.Millisecond,
		"ending the session ends the host process")
	require.Eventually(t, func() bool { return len(ts.Sessions.List()) == 0 }, sessiontest.HostWait, 10*time.Millisecond)
	_, err = os.Stat(list[0].Socket)
	assert.ErrorIs(t, err, os.ErrNotExist, "the host removed its socket")
}

func TestTerminalHandlerTakeover(t *testing.T) {
	ts := newCatTestServer()
	wsURL := newWSTestServer(t, ts)
	_, ch, _, err := dialAndRead(t, wsURL, nil)
	require.NoError(t, err)
	var id string
	require.Eventually(t, func() bool {
		list := ts.Sessions.List()
		if len(list) == 1 && list[0].ClientID != "" {
			id = list[0].ID
			return true
		}
		return false
	}, sessiontest.HostWait, 10*time.Millisecond)

	// Another client takes the session over: the first WebSocket closes,
	// and the session keeps running.
	var other sessiontest.Collector
	_, err = ts.Sessions.Attach(id, "other", &other, nil)
	require.NoError(t, err)
	readUntilContains(ch, "\x00never", sessiontest.HostWait) // returns once ch closes
	_, ok := <-ch
	assert.False(t, ok, "the displaced WebSocket is closed")
	sess, _, found := ts.Sessions.Get(id)
	require.True(t, found, "a taken-over session is not killed")
	_, err = sess.Write([]byte("stillalive\n"))
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(other.String(), "stillalive") }, sessiontest.HostWait, 5*time.Millisecond)
	require.NoError(t, sess.Kill())
}
