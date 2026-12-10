package src

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/cmmorrow/b3tty/src/auth"
	"github.com/cmmorrow/b3tty/src/logger"
)

// MAX_NICKNAME_LENGTH caps a session nickname, in characters.
const MAX_NICKNAME_LENGTH = 64

// SessionJSON is a session as the API and the sessions broadcast describe
// it. It carries metadata only: never terminal output, and never the
// session's token.
type SessionJSON struct {
	ID       string       `json:"id"`
	Nickname string       `json:"nickname"`
	Mode     SessionMode  `json:"mode"`
	Profile  string       `json:"profile"`
	State    SessionState `json:"state"`
	Attached bool         `json:"attached"`
	Created  time.Time    `json:"createdAt"`
	Cols     uint16       `json:"cols"`
	Rows     uint16       `json:"rows"`
}

func newSessionJSON(info SessionInfo) SessionJSON {
	return SessionJSON{
		ID:       info.ID,
		Nickname: info.Nickname,
		Mode:     info.Mode,
		Profile:  info.Profile,
		State:    info.State,
		Attached: info.ClientID != "",
		Created:  info.CreatedAt.UTC(),
		Cols:     info.Cols,
		Rows:     info.Rows,
	}
}

// sessionListJSON describes every live session, oldest first.
func (ts *TerminalServer) sessionListJSON() []SessionJSON {
	list := ts.Sessions.List()
	out := make([]SessionJSON, len(list))
	for i, info := range list {
		out[i] = newSessionJSON(info)
	}
	return out
}

// createSessionRequest is the body of POST /sessions.
type createSessionRequest struct {
	Mode     string `json:"mode"`
	Nickname string `json:"nickname"`
	Profile  string `json:"profile"`
	Cols     uint16 `json:"cols"`
	Rows     uint16 `json:"rows"`
}

// createSessionResponse answers POST /sessions. Token is the new session's
// own token, which its URL carries (see terminalHandler); quick sessions
// have none.
type createSessionResponse struct {
	SessionJSON
	Token string `json:"token,omitempty"`
}

// renameSessionRequest is the body of PATCH /sessions/<id>.
type renameSessionRequest struct {
	Nickname *string `json:"nickname"`
}

// validateNickname returns why nickname can't be used, or "" if it can.
// "" itself is allowed and means no nickname.
func validateNickname(nickname string) string {
	if nickname == "" {
		return ""
	}
	if strings.TrimSpace(nickname) != nickname {
		return "nickname must not start or end with spaces"
	}
	if !utf8.ValidString(nickname) {
		return "nickname must be valid UTF-8"
	}
	if utf8.RuneCountInString(nickname) > MAX_NICKNAME_LENGTH {
		return fmt.Sprintf("nickname must be at most %d characters", MAX_NICKNAME_LENGTH)
	}
	for _, r := range nickname {
		if unicode.IsControl(r) {
			return "nickname must not contain control characters"
		}
	}
	// So a name always means the same session, read as an id or a nickname.
	if ValidSessionID(nickname) {
		return "nickname must not look like a session id (8 hex digits)"
	}
	return ""
}

// sessionsHandler serves the session API:
//
//   - GET /sessions lists every live session.
//   - POST /sessions creates a persistent session and returns it with its
//     own token.
//   - GET /sessions/<name> describes one session.
//   - PATCH /sessions/<name> renames one: {"nickname": "..."}.
//   - DELETE /sessions/<name> kills one. With ?wait=1 it waits up to
//     SESSION_KILL_WAIT for the session to end and answers with a
//     SessionEnded (its exit code) instead of 204.
//
// <name> is a session id or a running session's nickname, the id tried
// first. Mutating requests require Sec-Fetch-Site: same-origin; validation
// failures are a 400 with a plain-text reason.
func (ts *TerminalServer) sessionsHandler(w http.ResponseWriter, r *http.Request) {
	name, hasName := strings.CutPrefix(r.URL.Path, "/sessions/")
	if !hasName {
		switch r.Method {
		case http.MethodGet:
			writeJSON(w, ts.sessionListJSON(), "sessions")
		case http.MethodPost:
			if requireSameOrigin(w, r) {
				return
			}
			ts.createSession(w, r)
		default:
			logger.Warnf("%s %s: method not allowed", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	switch r.Method {
	case http.MethodGet, http.MethodPatch, http.MethodDelete:
	default:
		logger.Warnf("%s %s: method not allowed", r.Method, r.URL.Path)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.Method != http.MethodGet && requireSameOrigin(w, r) {
		return
	}
	id, ok := ts.Sessions.Resolve(name)
	if !ok {
		http.Error(w, fmt.Sprintf("no running session is named %q", name), http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodGet:
		_, info, ok := ts.Sessions.Get(id)
		if !ok {
			http.Error(w, fmt.Sprintf("no running session is named %q", name), http.StatusNotFound)
			return
		}
		writeJSON(w, newSessionJSON(info), "sessions")
	case http.MethodPatch:
		ts.renameSession(w, r, id)
	case http.MethodDelete:
		if wait := r.URL.Query().Get("wait"); wait != "" {
			if wait != "1" {
				http.Error(w, fmt.Sprintf("wait must be \"1\", not %q", wait), http.StatusBadRequest)
				return
			}
			ended, err := ts.Sessions.KillAndWait(id, SESSION_KILL_WAIT)
			if err != nil {
				if errors.Is(err, ErrSessionNotFound) {
					http.Error(w, err.Error(), http.StatusNotFound)
					return
				}
				logger.Errorf("kill session %s: %v", id, err)
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			writeJSON(w, ended, "sessions")
			return
		}
		if err := ts.Sessions.Kill(id); err != nil {
			if errors.Is(err, ErrSessionNotFound) {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			logger.Errorf("kill session %s: %v", id, err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		logger.Debugf("session %s: kill requested", id)
		w.WriteHeader(http.StatusNoContent)
	}
}

func (ts *TerminalServer) createSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, MAX_REQUEST_BODY_SIZE)
	var req createSessionRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		logger.Warnf("%s %s: bad request: %v", r.Method, r.URL.Path, err)
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	mode := SessionPersistent
	switch req.Mode {
	case "", "persistent":
	case "quick":
		// A quick session belongs to the tab that opens it (a /ws without
		// ?session=), and no other tab can attach to it, so one created
		// here could never be used.
		http.Error(w, "quick sessions are opened by a tab, not created through the API", http.StatusBadRequest)
		return
	default:
		http.Error(w, fmt.Sprintf("mode must be %q or %q", "persistent", "quick"), http.StatusBadRequest)
		return
	}
	if reason := validateNickname(req.Nickname); reason != "" {
		http.Error(w, reason, http.StatusBadRequest)
		return
	}

	profileName := req.Profile
	if profileName == "" {
		profileName = DEFAULT_PROFILE_NAME
	}
	ts.StateMu.RLock()
	profile, profileOK := ts.Profiles[profileName]
	cols, rows := uint16(DEFAULT_COLS), uint16(DEFAULT_ROWS)
	if ts.Client != nil && ts.Client.Columns > 0 && ts.Client.Rows > 0 {
		cols, rows = uint16(ts.Client.Columns), uint16(ts.Client.Rows)
	}
	ts.StateMu.RUnlock()
	if !profileOK {
		http.Error(w, fmt.Sprintf("no profile is named %q", profileName), http.StatusBadRequest)
		return
	}
	if req.Cols > 0 && req.Rows > 0 {
		cols, rows = req.Cols, req.Rows
	}

	info, _, err := ts.Sessions.Create(NewSessionOptions{
		Mode:        mode,
		Nickname:    req.Nickname,
		ProfileName: profileName,
		Profile:     profile,
		Cols:        cols,
		Rows:        rows,
	})
	if err != nil {
		if errors.Is(err, ErrNicknameTaken) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		logger.Errorf("create session: %v", err)
		http.Error(w, "could not start the session: "+err.Error(), http.StatusInternalServerError)
		return
	}
	token, _ := ts.Sessions.SessionToken(info.ID)
	logger.Debugf("session %s: created %s session %q", info.ID, info.Mode, info.Nickname)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	writeJSON(w, createSessionResponse{SessionJSON: newSessionJSON(info), Token: token}, "sessions")
}

func (ts *TerminalServer) renameSession(w http.ResponseWriter, r *http.Request, id string) {
	r.Body = http.MaxBytesReader(w, r.Body, MAX_REQUEST_BODY_SIZE)
	var req renameSessionRequest
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		logger.Warnf("%s %s: bad request: %v", r.Method, r.URL.Path, err)
		http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.Nickname == nil {
		http.Error(w, "nickname is required", http.StatusBadRequest)
		return
	}
	if reason := validateNickname(*req.Nickname); reason != "" {
		http.Error(w, reason, http.StatusBadRequest)
		return
	}
	if err := ts.Sessions.Rename(id, *req.Nickname); err != nil {
		switch {
		case errors.Is(err, ErrNicknameTaken), errors.Is(err, ErrSessionKillOnly):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, ErrSessionNotFound):
			http.Error(w, err.Error(), http.StatusNotFound)
		default:
			logger.Errorf("rename session %s: %v", id, err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}
	_, info, ok := ts.Sessions.Get(id)
	if !ok {
		http.Error(w, fmt.Sprintf("session %s ended", id), http.StatusNotFound)
		return
	}
	writeJSON(w, newSessionJSON(info), "sessions")
}

// broadcastSessions sends the session list to every open tab, as a
// { type: "sessions", sessions: [...] } message. The SessionManager runs
// it (OnChange) whenever a session is created, renamed, attached,
// detached or removed.
func (ts *TerminalServer) broadcastSessions() {
	ts.broadcastJSON(struct {
		Type     string        `json:"type"`
		Sessions []SessionJSON `json:"sessions"`
	}{Type: "sessions", Sessions: ts.sessionListJSON()})
}

// sessionTokenValid reports whether token is the own token of the
// persistent session that name (an id or nickname) names. A session token
// opens only its own session on / and /ws.
func (ts *TerminalServer) sessionTokenValid(name, token string) bool {
	if ts.Sessions == nil || name == "" || token == "" {
		return false
	}
	id, ok := ts.Sessions.Resolve(name)
	return ok && ts.Sessions.ValidSessionToken(id, token)
}

// pageTokenValid is the token check for / and /ws: the run token, or the
// own token of the session the request names in ?session=.
func (ts *TerminalServer) pageTokenValid(r *http.Request) bool {
	q := r.URL.Query()
	token := q.Get("token")
	return auth.ValidToken(token, ts.Token) || ts.sessionTokenValid(q.Get("session"), token)
}
