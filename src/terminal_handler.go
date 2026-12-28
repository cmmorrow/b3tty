package src

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/cmmorrow/b3tty/src/auth"
	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/cmmorrow/b3tty/src/session"
	"github.com/gorilla/websocket"
)

// wsClient wraps a WebSocket connection with a write mutex so that the PTY
// output goroutine and broadcastSettings can both write without data races.
type wsClient struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:    BUFFER_SIZE,
	WriteBufferSize:   BUFFER_SIZE,
	EnableCompression: false,
	// CheckOrigin rejects cross-origin WebSocket upgrade requests. An absent
	// Origin header (non-browser clients) is allowed; any browser-sent Origin
	// must match the Host the browser used to reach this server, preventing
	// third-party pages from silently opening terminal connections.
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return u.Host == r.Host
	},
}

// parseResizeMessage tries to unmarshal message as a JSON resize command of the form
// {"type":"resize","cols":N,"rows":N}. On success it returns (cols, rows, true).
// Any parse failure or a non-"resize" type returns (0, 0, false).
func parseResizeMessage(message []byte) (uint16, uint16, bool) {
	var msg struct {
		Type string `json:"type"`
		Cols uint16 `json:"cols"`
		Rows uint16 `json:"rows"`
	}
	if err := json.Unmarshal(message, &msg); err == nil && msg.Type == "resize" {
		return msg.Cols, msg.Rows, true
	}
	return 0, 0, false
}

// logFirstSessionTiming logs, in debug mode only and at most once per server
// lifetime, the time elapsed between process start (ts.StartTime) and the
// first WebSocket session's pty becoming ready — a one-time "time to first
// interactive session" startup metric, not a per-connection one, so later
// sessions (reconnects, additional tabs) are deliberately not logged again.
func (ts *TerminalServer) logFirstSessionTiming() {
	ts.WSEstablishedOnce.Do(func() {
		logger.Debugf("time from server start to websocket+pty established: %dms", time.Since(ts.StartTime).Milliseconds())
	})
}

// wsOutput is a Session's output target: it sends each chunk to the
// WebSocket as a binary message. Output that arrives before start is held
// back, so live output can't overtake the replay start sends first. failed
// is closed on the first write error, after which the session detaches it.
type wsOutput struct {
	client   *wsClient
	failed   chan struct{}
	failOnce sync.Once

	mu      sync.Mutex // guards started and pending, and orders writes
	started bool
	pending []byte
}

func newWSOutput(client *wsClient) *wsOutput {
	return &wsOutput{client: client, failed: make(chan struct{})}
}

// start sends the replay, then any output held back, then lets output
// through. The replay is always one binary message, even when empty, so the
// tab knows which message it is.
func (o *wsOutput) start(replay []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.started = true
	if replay == nil {
		replay = []byte{}
	}
	if err := o.send(replay); err == nil && len(o.pending) > 0 {
		_ = o.send(o.pending)
	}
	o.pending = nil
}

func (o *wsOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.started {
		o.pending = append(o.pending, p...)
		return len(p), nil
	}
	if err := o.send(p); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (o *wsOutput) send(p []byte) error {
	o.client.mu.Lock()
	o.client.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	err := o.client.conn.WriteMessage(websocket.BinaryMessage, p)
	o.client.mu.Unlock()
	if err != nil {
		logger.Errorf("write from pty: %v", err)
		o.failOnce.Do(func() { close(o.failed) })
	}
	return err
}

// sessionControl is the server → tab control message about the tab's own
// session, { type: "session", state, ... }:
//
//   - "attached": sent once the tab is attached, before any output (the
//     replay follows), with the session's description and, for a
//     persistent session, the current run token: the token exchange, so a
//     tab opened with only its session's token can make REST calls. A tab
//     on a persistent session that authenticated with the run token (one
//     this /ws created, or one opened from the session manager) also gets
//     the session's own token, for its URL.
//   - "taken-over": another tab attached to the session, or already had it
//     when this one tried to reconnect; the WebSocket closes next, and the
//     tab must not reconnect on its own.
//   - "unavailable": the session the tab named has ended, or its token isn't
//     valid; the WebSocket closes next, and retrying can't help. It is the
//     only message sent, and the only one a request without a valid token
//     gets (refuseUnavailable).
//   - "exited": the shell ended, with its exit code (-1 for a signal).
//   - "disconnected": the server lost its connection to the session's
//     host; the session may still be running and can be re-attached.
type sessionControl struct {
	Type     string        `json:"type"`
	State    string        `json:"state"`
	Session  *session.JSON `json:"session,omitempty"`
	RunToken string        `json:"runToken,omitempty"`
	// SessionToken is the session's own token, on "attached" to a persistent
	// session only when the tab authenticated with the run token (including
	// a session default-session opened): the tab
	// puts it in its URL in place of the run token, which changes on every
	// restart. A tab that came with the session's token already has it.
	SessionToken string `json:"sessionToken,omitempty"`
	// AltScreen is set on "attached" when the replay leaves the alternate
	// screen on, so the tab can turn it on first if the replay no longer
	// holds the sequence that did (it was trimmed off the buffer's front).
	AltScreen bool `json:"altScreen,omitempty"`
	Code      *int `json:"code,omitempty"`
	// ClientID names this connection, on "attached". A tab that reconnects
	// sends it back as ?client=, so the server can tell its dropped
	// connection from another tab's.
	ClientID string `json:"clientId,omitempty"`
}

// writeControl sends msg to client as a JSON text message, holding the
// client's write mutex.
func writeControl(client *wsClient, msg any) {
	data, err := json.Marshal(msg)
	if err != nil {
		logger.Errorf("control message: %v", err)
		return
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	client.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if err := client.conn.WriteMessage(websocket.TextMessage, data); err != nil {
		logger.Debugf("write control message: %v", err)
	}
}

// refuseUnavailable answers a /ws naming a session that is gone, or giving a
// token that isn't valid for it. It says so over an upgraded WebSocket,
// because a browser hides a failed upgrade's status from the page, which would
// take it for a server that is down and keep retrying. Both cases get the same
// answer, so it doesn't tell someone without a token which sessions exist. The
// connection is never added to WSClients, so it gets no broadcasts.
func refuseUnavailable(w http.ResponseWriter, r *http.Request) {
	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Errorf("upgrader error: %v", err)
		return
	}
	defer ws.Close()
	writeControl(&wsClient{conn: ws}, sessionControl{Type: "session", State: "unavailable"})
}

// restoreSession is default-session auto: it attaches clientID to the most
// recently used persistent session that no tab is attached to, and reports
// false if there is none. It never takes a session over: one that another
// tab attaches to first is skipped for the next.
func (ts *TerminalServer) restoreSession(clientID string, out *wsOutput, onTakeover func()) (sess session.Session, info session.Info, replay []byte, altScreen bool, ok bool) {
	for _, c := range ts.Sessions.RestoreCandidates() {
		replay, altScreen, err := ts.Sessions.AttachDetached(c.ID, clientID, out, onTakeover)
		if err != nil {
			if !errors.Is(err, session.ErrAttached) && !errors.Is(err, session.ErrNotFound) {
				logger.Warnf("session %s: re-attach: %v", c.ID, err)
			}
			continue
		}
		sess, info, found := ts.Sessions.Get(c.ID)
		if !found {
			// It ended just after attaching; try the next.
			continue
		}
		return sess, info, replay, altScreen, true
	}
	return nil, session.Info{}, nil, false, false
}

// terminalHandler upgrades the HTTP connection to a WebSocket and bridges it
// to a Session from ts.Sessions (normally in a session host process).
//
// Without ?session=, it creates a session running the active profile's
// shell under a pty sized to the "cols"/"rows" query parameters (falling
// back to DEFAULT_COLS/DEFAULT_ROWS via parseSizeParams): a quick one, which
// closing the WebSocket kills, or with default-session new a persistent
// one, which closing the WebSocket only detaches. With auto, it first tries
// to re-attach to a detached session (restoreSession). ?mode=quick
// forces a quick session whatever the setting says (the Session menu's New
// Quick Session); it is the only mode the parameter takes.
//
// With ?session=<id or nickname>, it attaches to that persistent session,
// taking it over from any tab already attached, and resizes it to
// cols/rows when both are given. Closing the WebSocket only detaches it.
// The request may carry the session's own token instead of the run token.
// With &reconnect=1 (a tab retrying after its connection dropped, not a page
// load or Re-attach) it never takes over from another tab: the tab is told
// "taken-over" instead. &client= names the tab's dropped connection, which
// it may replace.
//
// Session output goes to the WebSocket through wsOutput, after the
// "attached" control message and the replay; a goroutine forwards
// WebSocket input and resizes to the session.
func (ts *TerminalServer) terminalHandler(w http.ResponseWriter, r *http.Request) {
	logger.Debugf(" %s -> %s %s %s", r.RemoteAddr, r.Host, r.Method, redactedURL(r.URL))
	logger.Debugf("content length: %d", r.ContentLength)
	// Checked before the upgrade: the upgrader's Origin check only stops
	// browsers on other sites, and lets through any client that sends no
	// Origin header at all, so without the token anyone who could reach the
	// port could open a shell.
	if !ts.pageTokenValid(r) {
		logger.Warnf("%s %s: forbidden: invalid or missing token", r.Method, r.URL.Path)
		if r.URL.Query().Get("session") != "" && !ts.Sessions.Closed() {
			refuseUnavailable(w, r)
			return
		}
		http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
		return
	}
	query := r.URL.Query()
	orgCols, orgRows := parseSizeParams(query)

	// mode is checked before the upgrade too, like an attach below.
	forceQuick := false
	switch m := query.Get("mode"); m {
	case "":
	case SESSION_MODE_QUICK:
		forceQuick = true
	default:
		http.Error(w, fmt.Sprintf("mode must be %q, not %q", SESSION_MODE_QUICK, m), http.StatusBadRequest)
		return
	}

	// An attach is checked before the upgrade too, so a bad one is an HTTP
	// error with a reason rather than a WebSocket that closes at once, except
	// for a session that is gone, which the tab must be told (refuseUnavailable).
	attachID := ""
	if name := query.Get("session"); name != "" {
		id, ok := ts.Sessions.Resolve(name)
		var info session.Info
		if ok {
			_, info, ok = ts.Sessions.Get(id)
		}
		switch {
		case !ok && ts.Sessions.Pending(name):
			// The tab sees a failed connection and tries again.
			http.Error(w, "the session is reconnecting; try again", http.StatusServiceUnavailable)
			return
		case !ok:
			logger.Debugf("no running session is named %q", name)
			refuseUnavailable(w, r)
			return
		case info.Mode != session.ModePersistent:
			http.Error(w, "a quick session belongs to its own tab and can't be attached", http.StatusConflict)
			return
		case info.State == session.StateNotResponding || info.State == session.StateOldHost:
			http.Error(w, fmt.Sprintf("session %s can only be killed (%s)", id, info.State), http.StatusConflict)
			return
		}
		attachID = id
	}

	ws, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		logger.Errorf("upgrader error: %v", err)
		return
	}
	defer ws.Close()
	connectedAt := time.Now()

	client := &wsClient{conn: ws}
	ts.WSClientsMu.Lock()
	ts.WSClients[ws] = client
	ts.WSClientsMu.Unlock()
	defer func() {
		ts.WSClientsMu.Lock()
		delete(ts.WSClients, ws)
		ts.WSClientsMu.Unlock()
	}()

	// takenOver is closed if another client attaches to the session. The
	// session lives on with the other client, so this handler must neither
	// kill nor detach it.
	takenOver := make(chan struct{})
	var takeoverOnce sync.Once
	onTakeover := func() { takeoverOnce.Do(func() { close(takenOver) }) }
	wasTakenOver := func() bool {
		select {
		case <-takenOver:
			return true
		default:
			return false
		}
	}
	clientID, err := session.NewID()
	if err != nil {
		logger.Errorf("client id: %v", err)
		return
	}
	out := newWSOutput(client)

	spawnStart := time.Now()
	var sess session.Session
	var info session.Info
	// created is set when this handler started a persistent session (the
	// default-session setting), whose own token the tab then gets so its URL
	// can name the session and outlive the run token.
	created := false
	// restored is set when default-session auto re-attached this tab to a
	// detached session; it is then already attached, with replay and
	// altScreen.
	restored := false
	var replay []byte
	var altScreen bool
	if attachID == "" {
		ts.StateMu.RLock()
		profileName := ts.ProfileName
		profile := ts.Profiles[profileName]
		defaultMode := DefaultSessionMode(DEFAULT_SESSION_MODE)
		if ts.Client != nil && ts.Client.DefaultSession != "" {
			defaultMode = ts.Client.DefaultSession
		}
		ts.StateMu.RUnlock()

		if !forceQuick && defaultMode == SESSION_MODE_AUTO {
			sess, info, replay, altScreen, restored = ts.restoreSession(clientID, out, onTakeover)
		}
		if !restored {
			mode := session.ModeQuick
			if !forceQuick && defaultMode != SESSION_MODE_QUICK {
				mode = session.ModePersistent
			}
			opts := session.CreateOptions{
				Mode:        mode,
				ProfileName: profileName,
				Profile:     profile,
				Cols:        orgCols,
				Rows:        orgRows,
			}
			info, sess, err = ts.Sessions.Create(opts)
			if err != nil && mode == session.ModePersistent {
				// A persistent session needs its own host; the tab still gets a
				// shell, as a quick session, which runs in the server.
				logger.Warnf("start persistent session: %v; opening a quick session instead", err)
				opts.Mode = session.ModeQuick
				info, sess, err = ts.Sessions.Create(opts)
			}
			if err != nil {
				logger.Errorf("start session: %v", err)
				return
			}
			created = info.Mode == session.ModePersistent
		}
	} else {
		var ok bool
		if sess, info, ok = ts.Sessions.Get(attachID); !ok {
			logger.Warnf("session %s ended before it could be attached", attachID)
			return
		}
	}
	persistent := info.Mode == session.ModePersistent

	defer func() {
		switch {
		case wasTakenOver():
		case persistent:
			ts.Sessions.Detach(info.ID, clientID)
		default:
			// A quick session ends with its WebSocket.
			_ = sess.Kill()
		}
	}()
	if !restored {
		if attachID != "" && query.Get("reconnect") == "1" {
			replay, altScreen, err = ts.Sessions.Reattach(info.ID, clientID, query.Get("client"), out, onTakeover)
		} else {
			replay, altScreen, err = ts.Sessions.AttachScreen(info.ID, clientID, out, onTakeover)
		}
		if errors.Is(err, session.ErrAttached) {
			logger.Debugf("session %s: another tab has it; not taking it back on a reconnect", info.ID)
			writeControl(client, sessionControl{Type: "session", State: "taken-over"})
			return
		}
		if err != nil {
			logger.Errorf("attach session: %v", err)
			return
		}
	}
	attached := sessionControl{Type: "session", State: "attached", AltScreen: altScreen, ClientID: clientID}
	if _, cur, ok := ts.Sessions.Get(info.ID); ok {
		j := session.NewJSON(cur)
		attached.Session = &j
	}
	if persistent {
		attached.RunToken = ts.Token
	}
	// No-auth mode has no run token to replace.
	byRunToken := ts.Token != "" && auth.ValidToken(query.Get("token"), ts.Token)
	if created || (persistent && byRunToken) {
		attached.SessionToken, _ = ts.Sessions.SessionToken(info.ID)
	}
	writeControl(client, attached)
	out.start(replay)
	if persistent && query.Has("cols") && query.Has("rows") && orgCols > 0 && orgRows > 0 {
		if err := ts.Sessions.Resize(info.ID, orgCols, orgRows); err != nil {
			logger.Errorf("resize session %s: %v", info.ID, err)
		}
	}
	where := "session host"
	if info.InProcess {
		where = "in-process session"
	}
	verb := "started and attached"
	switch {
	case restored:
		verb = "re-attached (default-session auto)"
	case attachID != "":
		verb = "attached"
	}
	logger.Debugf("session %s: %s %s in %dms", info.ID, where, verb, time.Since(spawnStart).Milliseconds())
	ts.logFirstSessionTiming()

	// done is closed just before the handler closes the WebSocket on its
	// own (the session ended, was taken over, or writing to the WebSocket
	// failed). This lets the input goroutine distinguish a planned
	// shutdown from a genuine unexpected error.
	done := make(chan struct{})
	// inputDone is closed when the input goroutine stops: the WebSocket
	// closed, or input couldn't be written to the session.
	inputDone := make(chan struct{})

	// Handle input from the WebSocket
	go func() {
		defer close(inputDone)
		for {
			msgType, message, err := ws.ReadMessage()
			if err != nil {
				select {
				case <-done:
					// ws.Close() was called by us after the session ended or
					// was taken over — not an error.
					logger.Warn("websocket closed after terminal session ended")
				default:
					switch err.(type) {
					case *websocket.CloseError:
						// Connections dropped in under 3 seconds are almost always
						// browser speculative loads (e.g. Safari paste-to-address-bar
						// prefetch) rather than genuine session failures.
						if time.Since(connectedAt) < 3*time.Second {
							logger.Debugf("websocket closed after %s (likely speculative browser load)", time.Since(connectedAt).Round(time.Millisecond))
						} else if persistent {
							logger.Debugf("session %s: websocket closed; detaching", info.ID)
						} else {
							logger.Warn("cannot read from websocket: unexpectedly closed")
						}
					default:
						logger.Errorf("websocket read: %v", err)
					}
				}
				return
			}
			if wasTakenOver() {
				return
			}
			if msgType == websocket.TextMessage {
				if cols, rows, ok := parseResizeMessage(message); ok {
					if cols == 0 || rows == 0 {
						logger.Warnf("ignoring resize to invalid dimensions: cols=%d rows=%d", cols, rows)
						continue
					}
					logger.Debugf("resizing to %d, %d", cols, rows)
					if err := ts.Sessions.Resize(info.ID, cols, rows); err != nil {
						logger.Errorf("error calling pty resize: %v", err)
					}
					continue
				}
			}
			if _, err := sess.Write(message); err != nil {
				if errors.Is(err, os.ErrClosed) {
					logger.Debugf("write to pty: %v", err)
				} else {
					logger.Errorf("write to pty: %v", err)
				}
				return
			}
		}
	}()

	// Wait for the session to end, the WebSocket to close, a write to the
	// WebSocket to fail, or another tab to take the session over. The tab
	// is told which before its WebSocket closes. Returning runs the
	// deferred Kill or Detach, and ws.Close.
	select {
	case <-sess.Done():
		ended := true
		if rs, ok := sess.(*session.Remote); ok {
			ended = rs.GotExited()
		}
		if ended {
			code := sess.ExitCode()
			writeControl(client, sessionControl{Type: "session", State: "exited", Code: &code})
		} else if persistent && !ts.Sessions.Closed() {
			// Not when the server is stopping: Shutdown drops host
			// connections on purpose, and the host is fine. The tab sees
			// its WebSocket close and reconnects once the server is back.
			writeControl(client, sessionControl{Type: "session", State: "disconnected"})
		}
	case <-takenOver:
		logger.Debugf("session %s: taken over by another client", info.ID)
		writeControl(client, sessionControl{Type: "session", State: "taken-over"})
	case <-out.failed:
	case <-inputDone:
	}
	close(done)
}
