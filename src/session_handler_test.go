package src

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src/auth"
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

// sessionTestServer is a real HTTP server with every route (newMux), whose
// default profile runs cat. Sessions left when the test ends are killed.
type sessionTestServer struct {
	ts   *TerminalServer
	base string // http://host:port
}

// newSessionTestServer starts the server. withOpts, if given, change its
// manager's options before the manager is made.
func newSessionTestServer(t *testing.T, withOpts ...func(*session.ManagerOptions)) *sessionTestServer {
	t.Helper()
	ts := newCatTestServer()
	if len(withOpts) > 0 {
		ts.Sessions.Shutdown()
		opts := session.ManagerOptions{Spawn: session.SpawnInProcessHost(testSocketDir), CommandSleep: func(time.Duration) {}}
		for _, f := range withOpts {
			f(&opts)
		}
		ts.Sessions = session.NewManager(opts)
	}
	server := httptest.NewServer(ts.newMux())
	t.Cleanup(func() {
		for _, s := range ts.Sessions.List() {
			_ = ts.Sessions.Kill(s.ID)
		}
		require.Eventually(t, func() bool { return len(ts.Sessions.List()) == 0 }, sessiontest.HostWait, 10*time.Millisecond)
		server.Close()
		ts.Sessions.Shutdown()
	})
	return &sessionTestServer{ts: ts, base: server.URL}
}

// do sends an API request with the run token and returns the status and
// body. header may add or override headers.
func (s *sessionTestServer) do(t *testing.T, method, path, body string, header http.Header) (int, string) {
	t.Helper()
	return s.doWithToken(t, method, path, body, s.ts.Token, header)
}

func (s *sessionTestServer) doWithToken(t *testing.T, method, path, body, token string, header http.Header) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.base+path, strings.NewReader(body))
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range header {
		req.Header[k] = v
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

// get fetches a page route (/, /background) with a query string.
func (s *sessionTestServer) get(t *testing.T, path string, q url.Values) (int, string) {
	t.Helper()
	resp, err := http.Get(s.base + path + "?" + q.Encode())
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(data)
}

type createdSessionJSON struct {
	session.JSON
	Token string `json:"token"`
}

// create makes a persistent session through POST /sessions.
func (s *sessionTestServer) create(t *testing.T, nickname string) createdSessionJSON {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"mode": "persistent", "nickname": nickname})
	status, resp := s.do(t, http.MethodPost, "/sessions", string(body), nil)
	require.Equal(t, http.StatusCreated, status, resp)
	var c createdSessionJSON
	require.NoError(t, json.Unmarshal([]byte(resp), &c))
	return c
}

func (s *sessionTestServer) list(t *testing.T) []session.JSON {
	t.Helper()
	status, resp := s.do(t, http.MethodGet, "/sessions", "", nil)
	require.Equal(t, http.StatusOK, status, resp)
	var list []session.JSON
	require.NoError(t, json.Unmarshal([]byte(resp), &list))
	return list
}

// wsURL is /ws with the given query parameters.
func (s *sessionTestServer) wsURL(q url.Values) string {
	return "ws" + strings.TrimPrefix(s.base, "http") + "/ws?" + q.Encode()
}

// wsMessage is one message read from a WebSocket.
type wsMessage struct {
	text bool
	data []byte
}

// dialWS dials /ws and reads it on one goroutine, publishing every message
// with its type until the connection closes, when the channel is closed.
func dialWS(t *testing.T, wsURL string) (*websocket.Conn, <-chan wsMessage, *http.Response, error) {
	t.Helper()
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		return nil, nil, resp, err
	}
	t.Cleanup(func() { conn.Close() })
	ch := make(chan wsMessage, 256)
	go func() {
		defer close(ch)
		for {
			typ, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			ch <- wsMessage{text: typ == websocket.TextMessage, data: data}
		}
	}()
	return conn, ch, resp, nil
}

// tabReader reads a dialWS channel, keeping binary output and JSON control
// messages apart.
type tabReader struct {
	ch       <-chan wsMessage
	output   strings.Builder
	controls []map[string]any
	closed   bool
}

func newTabReader(ch <-chan wsMessage) *tabReader { return &tabReader{ch: ch} }

// until reads until done reports true, the connection closes, or sessiontest.HostWait
// passes, and returns whether done reported true.
func (r *tabReader) until(done func() bool) bool {
	deadline := time.NewTimer(sessiontest.HostWait)
	defer deadline.Stop()
	for !done() {
		if r.closed {
			return false
		}
		select {
		case m, ok := <-r.ch:
			if !ok {
				r.closed = true
				continue
			}
			if !m.text {
				r.output.Write(m.data)
				continue
			}
			var msg map[string]any
			if json.Unmarshal(m.data, &msg) == nil {
				r.controls = append(r.controls, msg)
			}
		case <-deadline.C:
			return false
		}
	}
	return true
}

// control waits for a control message of type typ (and, for "session",
// state) and returns the first one.
func (r *tabReader) control(typ, state string) map[string]any {
	var found map[string]any
	r.until(func() bool {
		for _, c := range r.controls {
			if c["type"] == typ && (state == "" || c["state"] == state) {
				found = c
				return true
			}
		}
		return false
	})
	return found
}

func (r *tabReader) waitOutput(want string) bool {
	return r.until(func() bool { return strings.Contains(r.output.String(), want) })
}

func (r *tabReader) waitClosed() bool {
	r.until(func() bool { return false })
	return r.closed
}

func sessionState(ts *TerminalServer, id string) session.State {
	_, info, ok := ts.Sessions.Get(id)
	if !ok {
		return ""
	}
	return info.State
}

// keepHostKillable holds a second connection to the in-process host on
// socket and kills the session through it when the test ends, for tests
// in which the manager drops the host and removes its socket.
func keepHostKillable(t *testing.T, socket string) {
	t.Helper()
	rs, _, err := session.DialRemote(socket)
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = rs.Kill()
		select {
		case <-rs.Done():
		case <-time.After(sessiontest.HostWait):
		}
		_ = rs.Close()
	})
}

func crossSite() http.Header { return http.Header{"Sec-Fetch-Site": {"cross-site"}} }

// ---------------------------------------------------------------------------
// REST endpoints
// ---------------------------------------------------------------------------

func TestSessionsAPI(t *testing.T) {
	t.Run("POST creates a persistent session with its own token, and GET lists it", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "builder")
		assert.Len(t, c.ID, 8)
		assert.Equal(t, "builder", c.Nickname)
		assert.Equal(t, session.ModePersistent, c.Mode)
		assert.Equal(t, "default", c.Profile)
		assert.Equal(t, session.StateDetached, c.State)
		assert.False(t, c.Attached)
		assert.Equal(t, uint16(80), c.Cols, "the configured size")
		assert.Len(t, c.Token, auth.TOKEN_LENGTH)
		want, _ := s.ts.Sessions.SessionToken(c.ID)
		assert.Equal(t, want, c.Token)

		list := s.list(t)
		require.Len(t, list, 1)
		assert.Equal(t, c.JSON, list[0])
		_, raw := s.do(t, http.MethodGet, "/sessions", "", nil)
		assert.NotContains(t, raw, c.Token, "the list never carries a token")
		assert.Contains(t, raw, `"createdAt":"`)
	})

	t.Run("POST takes a size and a profile", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Profiles["other"] = profile.Profile{Shell: "cat"}
		status, resp := s.do(t, http.MethodPost, "/sessions", `{"profile":"other","cols":100,"rows":30}`, nil)
		require.Equal(t, http.StatusCreated, status, resp)
		var c createdSessionJSON
		require.NoError(t, json.Unmarshal([]byte(resp), &c))
		assert.Equal(t, "other", c.Profile)
		assert.Equal(t, uint16(100), c.Cols)
		assert.Equal(t, uint16(30), c.Rows)
		assert.Equal(t, session.ModePersistent, c.Mode, "persistent is the default mode")
	})

	t.Run("POST rejects bad requests with a 400 and a reason", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.create(t, "taken")
		for name, tc := range map[string]struct{ body, reason string }{
			"quick mode":           {`{"mode":"quick"}`, "quick sessions are opened by a tab"},
			"unknown mode":         {`{"mode":"forever"}`, "mode must be"},
			"unknown profile":      {`{"profile":"nope"}`, `no profile is named "nope"`},
			"id-shaped nickname":   {`{"nickname":"deadbeef"}`, "must not look like a session id"},
			"control character":    {`{"nickname":"a\u0007b"}`, "control characters"},
			"surrounding spaces":   {`{"nickname":" a"}`, "spaces"},
			"too long":             {`{"nickname":"` + strings.Repeat("x", MAX_NICKNAME_LENGTH+1) + `"}`, "at most"},
			"taken nickname":       {`{"nickname":"taken"}`, "already used by a running session"},
			"unknown field":        {`{"nick":"x"}`, "invalid request body"},
			"malformed JSON":       {`{`, "invalid request body"},
			"wrong type for field": {`{"cols":"80"}`, "invalid request body"},
		} {
			t.Run(name, func(t *testing.T) {
				status, resp := s.do(t, http.MethodPost, "/sessions", tc.body, nil)
				assert.Equal(t, http.StatusBadRequest, status)
				assert.Contains(t, resp, tc.reason)
			})
		}
		assert.Len(t, s.list(t), 1, "nothing else was created")
	})

	t.Run("mutating requests from another site are refused", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "keep")
		status, _ := s.do(t, http.MethodPost, "/sessions", `{}`, crossSite())
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = s.do(t, http.MethodPatch, "/sessions/"+c.ID, `{"nickname":"x"}`, crossSite())
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = s.do(t, http.MethodDelete, "/sessions/"+c.ID, "", crossSite())
		assert.Equal(t, http.StatusForbidden, status)
		list := s.list(t)
		require.Len(t, list, 1)
		assert.Equal(t, "keep", list[0].Nickname)
	})

	t.Run("GET, PATCH and DELETE name a session by id or by nickname", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "first")
		status, resp := s.do(t, http.MethodGet, "/sessions/first", "", nil)
		require.Equal(t, http.StatusOK, status, resp)
		assert.Contains(t, resp, `"id":"`+c.ID+`"`)
		status, _ = s.do(t, http.MethodGet, "/sessions/"+c.ID, "", nil)
		assert.Equal(t, http.StatusOK, status)

		status, resp = s.do(t, http.MethodPatch, "/sessions/first", `{"nickname":"second"}`, nil)
		require.Equal(t, http.StatusOK, status, resp)
		assert.Contains(t, resp, `"nickname":"second"`)
		status, _ = s.do(t, http.MethodGet, "/sessions/first", "", nil)
		assert.Equal(t, http.StatusNotFound, status, "the old nickname no longer names it")

		status, _ = s.do(t, http.MethodDelete, "/sessions/second", "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		sessiontest.WaitRemoved(t, s.ts.Sessions, c.ID)
	})

	t.Run("an id is tried before a nickname", func(t *testing.T) {
		s := newSessionTestServer(t)
		a := s.create(t, "")
		b := s.create(t, "")
		// The API won't set an id-shaped nickname; the manager will.
		require.NoError(t, s.ts.Sessions.Rename(b.ID, a.ID))
		id, ok := s.ts.Sessions.Resolve(a.ID)
		require.True(t, ok)
		assert.Equal(t, a.ID, id)
	})

	t.Run("PATCH sends the rename to the host", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		status, resp := s.do(t, http.MethodPatch, "/sessions/"+c.ID, `{"nickname":"renamed"}`, nil)
		require.Equal(t, http.StatusOK, status, resp)
		_, info, _ := s.ts.Sessions.Get(c.ID)
		require.Eventually(t, func() bool {
			rs, hello, err := session.DialRemote(info.Socket)
			if err != nil {
				return false
			}
			_ = rs.Close()
			return hello.Nickname == "renamed"
		}, sessiontest.HostWait, 10*time.Millisecond)
	})

	t.Run("PATCH rejects a nickname another running session has, and bad bodies", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.create(t, "alpha")
		b := s.create(t, "beta")
		status, resp := s.do(t, http.MethodPatch, "/sessions/beta", `{"nickname":"alpha"}`, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, resp, "already used by a running session")
		status, _ = s.do(t, http.MethodPatch, "/sessions/beta", `{"nickname":"beta"}`, nil)
		assert.Equal(t, http.StatusOK, status, "keeping its own nickname is no collision")
		status, resp = s.do(t, http.MethodPatch, "/sessions/beta", `{}`, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, resp, "nickname is required")
		status, _ = s.do(t, http.MethodPatch, "/sessions/beta", `{"nickname":"0123abcd"}`, nil)
		assert.Equal(t, http.StatusBadRequest, status)
		status, resp = s.do(t, http.MethodPatch, "/sessions/beta", `{"nickname":""}`, nil)
		require.Equal(t, http.StatusOK, status, resp)
		assert.Contains(t, resp, `"nickname":""`, `"" clears it`)
		_, info, _ := s.ts.Sessions.Get(b.ID)
		assert.Empty(t, info.Nickname)
	})

	t.Run("unknown sessions and methods", func(t *testing.T) {
		s := newSessionTestServer(t)
		for _, m := range []string{http.MethodGet, http.MethodPatch, http.MethodDelete} {
			status, resp := s.do(t, m, "/sessions/nobody", `{"nickname":"x"}`, nil)
			assert.Equal(t, http.StatusNotFound, status, m)
			assert.Contains(t, resp, `no running session is named "nobody"`)
		}
		status, _ := s.do(t, http.MethodPut, "/sessions", "", nil)
		assert.Equal(t, http.StatusMethodNotAllowed, status)
		status, _ = s.do(t, http.MethodPost, "/sessions/x", "", nil)
		assert.Equal(t, http.StatusMethodNotAllowed, status)
	})

	t.Run("REST routes take the run token, never a session token", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		for _, r := range []struct{ method, path, body string }{
			{http.MethodGet, "/sessions", ""},
			{http.MethodPost, "/sessions", "{}"},
			{http.MethodPatch, "/sessions/" + c.ID, `{"nickname":"x"}`},
			{http.MethodDelete, "/sessions/" + c.ID, ""},
			{http.MethodGet, "/settings", ""},
		} {
			status, _ := s.doWithToken(t, r.method, r.path, r.body, c.Token, nil)
			assert.Equal(t, http.StatusForbidden, status, "%s %s", r.method, r.path)
		}
		assert.Len(t, s.list(t), 1)
	})

	t.Run("DELETE kills a kill-only session by signalling its pid", func(t *testing.T) {
		s := newSessionTestServer(t)
		pid, done := sessiontest.ChildProcess(t)
		check := sessiontest.HostWhileRunning(done)
		require.NoError(t, s.ts.Sessions.AdoptKillOnly(session.Info{
			ID: "0badc0de", Mode: session.ModePersistent, Nickname: "hung", PID: pid,
			CreatedAt: time.Now(), State: session.StateNotResponding,
		}, "hung-token", check, 10*time.Millisecond))

		list := s.list(t)
		require.Len(t, list, 1)
		assert.Equal(t, session.StateNotResponding, list[0].State)

		status, resp := s.do(t, http.MethodPatch, "/sessions/hung", `{"nickname":"x"}`, nil)
		assert.Equal(t, http.StatusBadRequest, status, "it can't be renamed")
		assert.Contains(t, resp, "can only be killed")
		_, _, wsResp, err := dialWS(t, s.wsURL(url.Values{"session": {"hung"}, "token": {"hung-token"}}))
		require.Error(t, err)
		assert.Equal(t, http.StatusConflict, wsResp.StatusCode, "or attached")

		status, _ = s.do(t, http.MethodDelete, "/sessions/hung", "", nil)
		assert.Equal(t, http.StatusNoContent, status)
		select {
		case <-done:
		case <-time.After(sessiontest.HostWait):
			t.Fatal("the pid was not signalled")
		}
		sessiontest.WaitRemoved(t, s.ts.Sessions, "0badc0de")
	})

	t.Run("DELETE ?wait=1 waits for the session to end and reports its exit code", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "waiter")
		status, resp := s.do(t, http.MethodDelete, "/sessions/waiter?wait=1", "", nil)
		require.Equal(t, http.StatusOK, status, resp)
		var ended session.Ended
		require.NoError(t, json.Unmarshal([]byte(resp), &ended))
		assert.Equal(t, c.ID, ended.ID)
		assert.Equal(t, "waiter", ended.Nickname)
		assert.True(t, ended.Ended)
		require.NotNil(t, ended.ExitCode)
		assert.Equal(t, -1, *ended.ExitCode, "cat was killed by a signal")
		_, _, ok := s.ts.Sessions.Get(c.ID)
		assert.False(t, ok, "already removed when the answer comes")

		status, resp = s.do(t, http.MethodDelete, "/sessions/waiter?wait=1", "", nil)
		assert.Equal(t, http.StatusNotFound, status)
		assert.Contains(t, resp, "no running session is named")
	})

	t.Run("DELETE ?wait=1 on a kill-only session reports an unknown exit code", func(t *testing.T) {
		s := newSessionTestServer(t)
		pid, done := sessiontest.ChildProcess(t)
		require.NoError(t, s.ts.Sessions.AdoptKillOnly(session.Info{
			ID: "0badc0de", Mode: session.ModePersistent, PID: pid, CreatedAt: time.Now(), State: session.StateNotResponding,
		}, "hung-token", sessiontest.HostWhileRunning(done), 10*time.Millisecond))
		status, resp := s.do(t, http.MethodDelete, "/sessions/0badc0de?wait=1", "", nil)
		require.Equal(t, http.StatusOK, status, resp)
		assert.JSONEq(t, `{"id":"0badc0de","nickname":"","ended":true,"exitCode":null}`, resp)
	})

	t.Run("DELETE rejects a wait other than 1", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		status, resp := s.do(t, http.MethodDelete, "/sessions/"+c.ID+"?wait=yes", "", nil)
		assert.Equal(t, http.StatusBadRequest, status)
		assert.Contains(t, resp, "wait must be")
		assert.Len(t, s.list(t), 1, "nothing was killed")
	})
}

// ---------------------------------------------------------------------------
// /ws?session=
// ---------------------------------------------------------------------------

func TestTerminalHandlerAttach(t *testing.T) {
	t.Run("attaches to a persistent session, detaches on close, and replays on re-attach", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "work")
		conn, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {"work"}, "token": {c.Token}, "cols": {"90"}, "rows": {"20"}}))
		require.NoError(t, err)
		tab := newTabReader(ch)
		attached := tab.control("session", "attached")
		require.NotNil(t, attached, "the attached message comes first")
		assert.Equal(t, s.ts.Token, attached["runToken"], "the token exchange: the run token, for REST calls")
		info := attached["session"].(map[string]any)
		assert.Equal(t, c.ID, info["id"])
		assert.Equal(t, true, info["attached"])
		require.Eventually(t, func() bool {
			_, i, _ := s.ts.Sessions.Get(c.ID)
			return i.Cols == 90 && i.Rows == 20
		}, sessiontest.HostWait, 10*time.Millisecond, "resized to the tab's size")

		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("remember me\n")))
		require.True(t, tab.waitOutput("remember me"))
		require.NoError(t, conn.Close())
		require.Eventually(t, func() bool { return sessionState(s.ts, c.ID) == session.StateDetached }, sessiontest.HostWait, 10*time.Millisecond,
			"closing the WebSocket detaches, it doesn't kill")

		_, ch2, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
		require.NoError(t, err)
		tab2 := newTabReader(ch2)
		require.NotNil(t, tab2.control("session", "attached"))
		assert.True(t, tab2.waitOutput("remember me"), "the replay")
	})

	t.Run("the replay is always the first binary message after attached, even empty", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "") // cat prints nothing until it reads input
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
		require.NoError(t, err)
		var sawAttached bool
		timeout := time.After(sessiontest.HostWait)
		for {
			select {
			case m, ok := <-ch:
				require.True(t, ok, "closed before the replay")
				if m.text {
					var msg map[string]any
					require.NoError(t, json.Unmarshal(m.data, &msg))
					if msg["type"] == "session" && msg["state"] == "attached" {
						sawAttached = true
					}
					continue
				}
				require.True(t, sawAttached, "the replay comes after attached")
				assert.Empty(t, m.data, "nothing to replay yet")
				return
			case <-timeout:
				t.Fatal("no replay message")
			}
		}
	})

	t.Run("tells a re-attaching tab when the replay leaves the alternate screen on", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		q := url.Values{"session": {c.ID}, "token": {c.Token}}
		conn, ch, _, err := dialWS(t, s.wsURL(q))
		require.NoError(t, err)
		tab := newTabReader(ch)
		attached := tab.control("session", "attached")
		require.NotNil(t, attached)
		assert.Nil(t, attached["altScreen"], "omitted while the normal screen is on")
		// cat writes the sequence back, as a full-screen program would.
		require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("\x1b[?1049h\n")))
		require.True(t, tab.waitOutput("\x1b[?1049h"))
		require.NoError(t, conn.Close())
		require.Eventually(t, func() bool { return sessionState(s.ts, c.ID) == session.StateDetached }, sessiontest.HostWait, 10*time.Millisecond)

		_, ch2, _, err := dialWS(t, s.wsURL(q))
		require.NoError(t, err)
		attached = newTabReader(ch2).control("session", "attached")
		require.NotNil(t, attached)
		assert.Equal(t, true, attached["altScreen"])
	})

	t.Run("a second tab takes the session over and the first is told", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		q := url.Values{"session": {c.ID}, "token": {c.Token}}
		_, ch1, _, err := dialWS(t, s.wsURL(q))
		require.NoError(t, err)
		tab1 := newTabReader(ch1)
		require.NotNil(t, tab1.control("session", "attached"))

		conn2, ch2, _, err := dialWS(t, s.wsURL(q))
		require.NoError(t, err)
		tab2 := newTabReader(ch2)
		require.NotNil(t, tab2.control("session", "attached"))

		assert.NotNil(t, tab1.control("session", "taken-over"))
		assert.True(t, tab1.waitClosed(), "the displaced tab's WebSocket closes")
		_, _, ok := s.ts.Sessions.Get(c.ID)
		require.True(t, ok, "a taken-over session keeps running")
		assert.Equal(t, session.StateAttached, sessionState(s.ts, c.ID), "the first tab's close doesn't detach the second")

		require.NoError(t, conn2.WriteMessage(websocket.TextMessage, []byte("still here\n")))
		assert.True(t, tab2.waitOutput("still here"))
	})

	t.Run("tells a tab naming an unknown session that it is unavailable, then closes", func(t *testing.T) {
		s := newSessionTestServer(t)
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {"nobody"}, "token": {s.ts.Token}}))
		require.NoError(t, err)
		tab := newTabReader(ch)
		assert.NotNil(t, tab.control("session", "unavailable"))
		assert.True(t, tab.waitClosed())
		assert.Empty(t, s.list(t), "no session was started")
	})

	t.Run("rejects a quick session before upgrading", func(t *testing.T) {
		s := newSessionTestServer(t)
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}}))
		require.NoError(t, err)
		quick := newTabReader(ch).control("session", "attached")
		require.NotNil(t, quick)
		assert.Nil(t, quick["runToken"], "a quick tab already has the run token")
		quickID := quick["session"].(map[string]any)["id"].(string)
		_, _, resp, err := dialWS(t, s.wsURL(url.Values{"session": {quickID}, "token": {s.ts.Token}}))
		require.Error(t, err)
		assert.Equal(t, http.StatusConflict, resp.StatusCode, "quick sessions belong to their tab")
	})

	t.Run("sends the shell's exit code", func(t *testing.T) {
		s := newSessionTestServer(t)
		for _, persistent := range []bool{false, true} {
			q := url.Values{"token": {s.ts.Token}}
			if persistent {
				q.Set("session", s.create(t, "").ID)
			}
			conn, ch, _, err := dialWS(t, s.wsURL(q))
			require.NoError(t, err)
			tab := newTabReader(ch)
			require.NotNil(t, tab.control("session", "attached"))
			require.NoError(t, conn.WriteMessage(websocket.TextMessage, []byte("\x04"))) // EOF: cat exits 0
			exited := tab.control("session", "exited")
			require.NotNil(t, exited, "persistent=%v", persistent)
			assert.Equal(t, float64(0), exited["code"])
			assert.True(t, tab.waitClosed())
		}
	})

	t.Run("a persistent tab isn't told the host is lost when the server shuts down", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
		require.NoError(t, err)
		tab := newTabReader(ch)
		require.NotNil(t, tab.control("session", "attached"))
		_, info, _ := s.ts.Sessions.Get(c.ID)
		keepHostKillable(t, info.Socket)
		s.ts.Sessions.Shutdown()
		assert.True(t, tab.waitClosed())
		assert.Nil(t, tab.control("session", "disconnected"), "the host is fine; the tab just reconnects")
	})

	t.Run("a tab reconnecting while the host is dialed again is told to retry, not that the session is gone", func(t *testing.T) {
		dialing, release := make(chan struct{}), make(chan struct{})
		s := newSessionTestServer(t, func(o *session.ManagerOptions) {
			o.Dial = func(string) (*session.Remote, session.HelloReplyMsg, error) {
				close(dialing)
				<-release
				return nil, session.HelloReplyMsg{}, errors.New("refused")
			}
			o.HostProcess = func(int, string) session.HostProcessState { return session.HostProcessGone }
		})
		c := s.create(t, "")
		sess, info, _ := s.ts.Sessions.Get(c.ID)
		keepHostKillable(t, info.Socket)
		require.NoError(t, sess.(*session.Remote).DropConnection())
		<-dialing
		for _, token := range []string{c.Token, s.ts.Token} {
			_, _, resp, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {token}}))
			require.Error(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
		}
		status, _ := s.get(t, "/", url.Values{"session": {c.ID}, "token": {c.Token}})
		assert.Equal(t, http.StatusOK, status, "the page loads and retries")

		close(release)
		require.Eventually(t, func() bool { return !s.ts.Sessions.Pending(c.ID) }, sessiontest.HostWait, 10*time.Millisecond)
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
		require.NoError(t, err)
		assert.NotNil(t, newTabReader(ch).control("session", "unavailable"), "its host turned out to be gone")
	})

	t.Run("while the server shuts down, a tab is refused so that it retries", func(t *testing.T) {
		s := newSessionTestServer(t)
		c := s.create(t, "")
		_, info, _ := s.ts.Sessions.Get(c.ID)
		keepHostKillable(t, info.Socket)
		s.ts.Sessions.Shutdown()
		for _, token := range []string{c.Token, s.ts.Token} {
			_, _, resp, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {token}}))
			require.Error(t, err)
			require.NotNil(t, resp)
		}
	})

	t.Run("a persistent tab is told when the server loses the host", func(t *testing.T) {
		// Dialing the host again fails, and its pid is gone: the session ends.
		s := newSessionTestServer(t, func(o *session.ManagerOptions) {
			o.Dial = func(string) (*session.Remote, session.HelloReplyMsg, error) {
				return nil, session.HelloReplyMsg{}, errors.New("refused")
			}
			o.HostProcess = func(int, string) session.HostProcessState { return session.HostProcessGone }
		})
		c := s.create(t, "")
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
		require.NoError(t, err)
		tab := newTabReader(ch)
		require.NotNil(t, tab.control("session", "attached"))
		sess, info, _ := s.ts.Sessions.Get(c.ID)
		keepHostKillable(t, info.Socket)
		require.NoError(t, sess.(*session.Remote).DropConnection())
		assert.NotNil(t, tab.control("session", "disconnected"))
		assert.Nil(t, tab.control("session", "exited"))
		sessiontest.WaitRemoved(t, s.ts.Sessions, c.ID)
	})
}

// ---------------------------------------------------------------------------
// Session tokens
// ---------------------------------------------------------------------------

func TestSessionTokens(t *testing.T) {
	s := newSessionTestServer(t)
	a := s.create(t, "a")
	b := s.create(t, "b")

	t.Run("/ accepts a session's token for that session only", func(t *testing.T) {
		status, body := s.get(t, "/", url.Values{"session": {a.ID}, "token": {a.Token}})
		assert.Equal(t, http.StatusOK, status)
		assert.NotContains(t, body, s.ts.Token, "the page never carries the run token")
		status, _ = s.get(t, "/", url.Values{"session": {"a"}, "token": {a.Token}})
		assert.Equal(t, http.StatusOK, status, "naming it by nickname")

		for name, q := range map[string]url.Values{
			"another session":       {"session": {b.ID}, "token": {a.Token}},
			"no session":            {"token": {a.Token}},
			"unknown session":       {"session": {"nobody"}, "token": {a.Token}},
			"a wrong token":         {"session": {a.ID}, "token": {a.Token + "x"}},
			"an empty token":        {"session": {a.ID}, "token": {""}},
			"no token at all":       {"session": {a.ID}},
			"b's token by nickname": {"session": {"a"}, "token": {b.Token}},
		} {
			status, body := s.get(t, "/", q)
			assert.Equal(t, http.StatusForbidden, status, name)
			assert.NotContains(t, body, s.ts.Token, name)
			if q.Has("session") {
				assert.Contains(t, body, "This session has ended, or its link is no longer valid.", name)
			} else {
				assert.Empty(t, body, name)
			}
		}
	})

	t.Run("/ws accepts a session's token for that session only, and never leaks the run token", func(t *testing.T) {
		for name, q := range map[string]url.Values{
			"another session": {"session": {b.ID}, "token": {a.Token}},
			"a wrong token":   {"session": {a.ID}, "token": {"nope"}},
			"unknown session": {"session": {"nobody"}, "token": {a.Token}},
		} {
			conn, _, err := websocket.DefaultDialer.Dial(s.wsURL(q), nil)
			require.NoError(t, err, name)
			_, msg, err := conn.ReadMessage()
			require.NoError(t, err, name)
			// Word for word the same, so it can't tell which sessions exist.
			assert.JSONEq(t, `{"type":"session","state":"unavailable"}`, string(msg), name)
			_, _, err = conn.ReadMessage()
			assert.Error(t, err, "%s: nothing follows, and the connection closes", name)
			_ = conn.Close()
		}
		_, _, resp, err := dialWS(t, s.wsURL(url.Values{"token": {a.Token}}))
		require.Error(t, err, "no session")
		require.NotNil(t, resp)
		assert.Equal(t, http.StatusForbidden, resp.StatusCode)
		assert.Equal(t, session.StateDetached, sessionState(s.ts, a.ID))
		assert.Equal(t, session.StateDetached, sessionState(s.ts, b.ID))
	})

	t.Run("/background accepts a session token", func(t *testing.T) {
		status, _ := s.get(t, "/background", url.Values{"token": {a.Token}})
		assert.Equal(t, http.StatusNotFound, status, "past the token check: no image is configured")
		status, _ = s.get(t, "/background", url.Values{"token": {"bogus"}})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = s.get(t, "/background", url.Values{})
		assert.Equal(t, http.StatusForbidden, status)
	})

	t.Run("a killed session's token stops working", func(t *testing.T) {
		c := s.create(t, "")
		status, _ := s.do(t, http.MethodDelete, "/sessions/"+c.ID, "", nil)
		require.Equal(t, http.StatusNoContent, status)
		sessiontest.WaitRemoved(t, s.ts.Sessions, c.ID)
		status, _ = s.get(t, "/", url.Values{"session": {c.ID}, "token": {c.Token}})
		assert.Equal(t, http.StatusForbidden, status)
		status, _ = s.get(t, "/background", url.Values{"token": {c.Token}})
		assert.Equal(t, http.StatusForbidden, status)
	})
}

// ---------------------------------------------------------------------------
// Sessions broadcast
// ---------------------------------------------------------------------------

// sessionsIn returns the sessions of a { type: "sessions" } message.
func sessionsIn(msg map[string]any) []map[string]any {
	raw, _ := msg["sessions"].([]any)
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m, ok := r.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func TestSessionsBroadcast(t *testing.T) {
	s := newSessionTestServer(t)
	_, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}}))
	require.NoError(t, err)
	tab := newTabReader(ch)

	// waitList waits for a sessions broadcast for which pred holds.
	waitList := func(what string, pred func([]map[string]any) bool) {
		t.Helper()
		seen := 0
		ok := tab.until(func() bool {
			for ; seen < len(tab.controls); seen++ {
				c := tab.controls[seen]
				if c["type"] == "sessions" && pred(sessionsIn(c)) {
					return true
				}
			}
			return false
		})
		require.True(t, ok, "no sessions broadcast %s", what)
	}
	find := func(list []map[string]any, id string) map[string]any {
		for _, m := range list {
			if m["id"] == id {
				return m
			}
		}
		return nil
	}

	c := s.create(t, "shared")
	waitList("with the new session", func(l []map[string]any) bool { return find(l, c.ID) != nil })

	status, _ := s.do(t, http.MethodPatch, "/sessions/"+c.ID, `{"nickname":"renamed"}`, nil)
	require.Equal(t, http.StatusOK, status)
	waitList("with the rename", func(l []map[string]any) bool {
		m := find(l, c.ID)
		return m != nil && m["nickname"] == "renamed"
	})

	conn, ch2, _, err := dialWS(t, s.wsURL(url.Values{"session": {c.ID}, "token": {c.Token}}))
	require.NoError(t, err)
	require.NotNil(t, newTabReader(ch2).control("session", "attached"))
	waitList("with the attach", func(l []map[string]any) bool {
		m := find(l, c.ID)
		return m != nil && m["attached"] == true && m["state"] == "attached"
	})
	require.NoError(t, conn.Close())
	waitList("with the detach", func(l []map[string]any) bool {
		m := find(l, c.ID)
		return m != nil && m["attached"] == false && m["state"] == "detached"
	})

	status, _ = s.do(t, http.MethodDelete, "/sessions/"+c.ID, "", nil)
	require.Equal(t, http.StatusNoContent, status)
	waitList("without the killed session", func(l []map[string]any) bool { return find(l, c.ID) == nil })

	for _, msg := range tab.controls {
		if msg["type"] == "sessions" {
			for _, m := range sessionsIn(msg) {
				assert.NotContains(t, m, "token", "metadata only")
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Part 5 leftover: a persistent session whose connection drops
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// default-session
// ---------------------------------------------------------------------------

func TestTerminalHandlerDefaultSession(t *testing.T) {
	t.Run("quick: a /ws with no session opens a quick session, with no session token", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_QUICK
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}}))
		require.NoError(t, err)
		attached := newTabReader(ch).control("session", "attached")
		require.NotNil(t, attached)
		assert.Equal(t, "quick", attached["session"].(map[string]any)["mode"])
		assert.Nil(t, attached["sessionToken"])
		assert.Nil(t, attached["runToken"])
	})

	t.Run("new: a /ws with no session creates a persistent one at the tab's size, which outlives the tab", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_NEW
		conn, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}, "cols": {"101"}, "rows": {"33"}}))
		require.NoError(t, err)
		attached := newTabReader(ch).control("session", "attached")
		require.NotNil(t, attached)
		info := attached["session"].(map[string]any)
		assert.Equal(t, "persistent", info["mode"])
		assert.Equal(t, s.ts.Token, attached["runToken"])
		id := info["id"].(string)
		token, ok := s.ts.Sessions.SessionToken(id)
		require.True(t, ok)
		assert.Equal(t, token, attached["sessionToken"], "the tab gets the session's own token for its URL")

		list := s.list(t)
		require.Len(t, list, 1)
		assert.Equal(t, id, list[0].ID)
		assert.Equal(t, uint16(101), list[0].Cols)
		assert.Equal(t, uint16(33), list[0].Rows)

		require.NoError(t, conn.Close())
		require.Eventually(t, func() bool { return sessionState(s.ts, id) == session.StateDetached }, sessiontest.HostWait, 10*time.Millisecond,
			"closing the tab only detaches it")

		// Re-attaching, as the tab's rewritten URL does, gives no session token.
		conn2, ch2, _, err := dialWS(t, s.wsURL(url.Values{"session": {id}, "token": {token}}))
		require.NoError(t, err)
		again := newTabReader(ch2).control("session", "attached")
		require.NotNil(t, again)
		assert.Nil(t, again["sessionToken"])
		require.NoError(t, conn2.Close())
		require.Eventually(t, func() bool { return sessionState(s.ts, id) == session.StateDetached }, sessiontest.HostWait, 10*time.Millisecond)

		// Attaching with the run token (the session manager's Attach) gets it,
		// so that tab can replace the run token in its URL too.
		_, ch3, _, err := dialWS(t, s.wsURL(url.Values{"session": {id}, "token": {s.ts.Token}}))
		require.NoError(t, err)
		byRun := newTabReader(ch3).control("session", "attached")
		require.NotNil(t, byRun)
		assert.Equal(t, token, byRun["sessionToken"])
		assert.Equal(t, s.ts.Token, byRun["runToken"])
	})

	t.Run("mode=quick opens a quick session even when the setting says new", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_NEW
		conn, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}, "mode": {"quick"}}))
		require.NoError(t, err)
		attached := newTabReader(ch).control("session", "attached")
		require.NotNil(t, attached)
		info := attached["session"].(map[string]any)
		assert.Equal(t, "quick", info["mode"])
		assert.Nil(t, attached["sessionToken"])
		assert.Nil(t, attached["runToken"])

		id := info["id"].(string)
		require.NoError(t, conn.Close())
		require.Eventually(t, func() bool {
			_, _, ok := s.ts.Sessions.Get(id)
			return !ok
		}, sessiontest.HostWait, 10*time.Millisecond, "closing the tab ends a quick session")
	})

	t.Run("any other mode is a 400 with a reason, before the upgrade", func(t *testing.T) {
		s := newSessionTestServer(t)
		for _, mode := range []string{"persistent", "forever"} {
			_, _, resp, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}, "mode": {mode}}))
			require.Error(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
			body, _ := io.ReadAll(resp.Body)
			assert.Contains(t, string(body), `mode must be "quick"`)
		}
		assert.Empty(t, s.list(t), "no session was started")
	})

	t.Run("auto: re-attaches to the most recently detached free session, else creates one", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_AUTO
		open := func(t *testing.T) (*websocket.Conn, *tabReader, map[string]any) {
			t.Helper()
			conn, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}, "cols": {"90"}, "rows": {"30"}}))
			require.NoError(t, err)
			r := newTabReader(ch)
			attached := r.control("session", "attached")
			require.NotNil(t, attached)
			return conn, r, attached
		}
		idOf := func(attached map[string]any) string { return attached["session"].(map[string]any)["id"].(string) }
		detached := func(id string) func() bool {
			return func() bool { return sessionState(s.ts, id) == session.StateDetached }
		}

		// With nothing to re-attach to, it creates a persistent session, as new does.
		conn1, r1, a1 := open(t)
		first := idOf(a1)
		assert.Equal(t, "persistent", a1["session"].(map[string]any)["mode"])
		token1, _ := s.ts.Sessions.SessionToken(first)
		assert.Equal(t, token1, a1["sessionToken"])
		require.NoError(t, conn1.WriteMessage(websocket.TextMessage, []byte("restoremarker\n")))
		require.True(t, r1.waitOutput("restoremarker"))

		// A second bare tab never takes the first's session over.
		conn2, _, a2 := open(t)
		second := idOf(a2)
		assert.NotEqual(t, first, second)

		// Closing the tabs (or the browser) detaches both: first, then second.
		require.NoError(t, conn1.Close())
		require.Eventually(t, detached(first), sessiontest.HostWait, 10*time.Millisecond)
		time.Sleep(20 * time.Millisecond)
		require.NoError(t, conn2.Close())
		require.Eventually(t, detached(second), sessiontest.HostWait, 10*time.Millisecond)

		// The next bare tab gets the most recently detached one, with the
		// session's own token for its URL.
		_, _, a3 := open(t)
		assert.Equal(t, second, idOf(a3))
		token2, _ := s.ts.Sessions.SessionToken(second)
		assert.Equal(t, token2, a3["sessionToken"])
		assert.Equal(t, s.ts.Token, a3["runToken"])

		// Then the other free one, replaying its output.
		_, r4, a4 := open(t)
		assert.Equal(t, first, idOf(a4))
		assert.True(t, r4.waitOutput("restoremarker"), "a re-attached tab gets the replay")

		// With every session attached, it creates a new one.
		_, _, a5 := open(t)
		assert.NotContains(t, []string{first, second}, idOf(a5))
		assert.Len(t, s.list(t), 3)
	})

	t.Run("auto: mode=quick still opens a quick session", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_AUTO
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}, "mode": {"quick"}}))
		require.NoError(t, err)
		attached := newTabReader(ch).control("session", "attached")
		require.NotNil(t, attached)
		assert.Equal(t, "quick", attached["session"].(map[string]any)["mode"])
	})

	t.Run("a reconnect never takes over from another tab, only from its own dropped connection", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_NEW
		_, ch1, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}}))
		require.NoError(t, err)
		a1 := newTabReader(ch1).control("session", "attached")
		require.NotNil(t, a1)
		id := a1["session"].(map[string]any)["id"].(string)
		first := a1["clientId"].(string)
		require.NotEmpty(t, first)
		again := func(client string) url.Values {
			return url.Values{"session": {id}, "token": {s.ts.Token}, "reconnect": {"1"}, "client": {client}}
		}

		// The server hasn't noticed that the first connection dropped.
		_, ch2, _, err := dialWS(t, s.wsURL(again(first)))
		require.NoError(t, err)
		a2 := newTabReader(ch2).control("session", "attached")
		require.NotNil(t, a2, "a tab may replace its own connection")
		second := a2["clientId"].(string)

		// Any other tab's reconnect, or one that never attached, is refused.
		for _, client := range []string{first, ""} {
			_, ch, _, err := dialWS(t, s.wsURL(again(client)))
			require.NoError(t, err)
			r := newTabReader(ch)
			require.NotNil(t, r.control("session", "taken-over"))
			assert.True(t, r.waitClosed())
			_, info, ok := s.ts.Sessions.Get(id)
			require.True(t, ok)
			assert.Equal(t, second, info.ClientID, "the session stays with the tab that has it")
		}

		// Without reconnect (a reload, a bookmark, Re-attach) it takes over.
		_, ch3, _, err := dialWS(t, s.wsURL(url.Values{"session": {id}, "token": {s.ts.Token}}))
		require.NoError(t, err)
		require.NotNil(t, newTabReader(ch3).control("session", "attached"))
	})

	t.Run("a change to the setting never converts an open session", func(t *testing.T) {
		s := newSessionTestServer(t)
		s.ts.Client.DefaultSession = SESSION_MODE_QUICK
		_, ch, _, err := dialWS(t, s.wsURL(url.Values{"token": {s.ts.Token}}))
		require.NoError(t, err)
		attached := newTabReader(ch).control("session", "attached")
		require.NotNil(t, attached)
		id := attached["session"].(map[string]any)["id"].(string)

		s.ts.StateMu.Lock()
		s.ts.Client.DefaultSession = SESSION_MODE_NEW
		s.ts.StateMu.Unlock()
		_, info, ok := s.ts.Sessions.Get(id)
		require.True(t, ok)
		assert.Equal(t, session.ModeQuick, info.Mode)
	})
}
