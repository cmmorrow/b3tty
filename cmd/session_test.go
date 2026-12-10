package cmd

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"github.com/cmmorrow/b3tty/src"
	"github.com/cmmorrow/b3tty/src/session"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sessionServer starts a test server for the session API under a temp HOME
// and writes a lock file pointing at it, with this process's pid so it
// counts as running.
func sessionServer(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	port, err := strconv.Atoi(u.Port())
	require.NoError(t, err)
	require.NoError(t, src.WriteLockFile(port, os.Getpid(), "tok", "http"))
}

// deadPID returns the pid of a process that has exited and been reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command("true")
	require.NoError(t, cmd.Run())
	return cmd.Process.Pid
}

func TestListSessions(t *testing.T) {
	t.Run("asks the running server", func(t *testing.T) {
		created := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
		sessionServer(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodGet, r.Method)
			assert.Equal(t, "/sessions", r.URL.Path)
			assert.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
			_ = json.NewEncoder(w).Encode([]session.JSON{{
				ID: "1a2b3c4d", Nickname: "work", Mode: session.ModePersistent, State: session.StateOldHost, Created: created,
			}})
		})
		list, err := listSessions()
		require.NoError(t, err)
		require.Len(t, list, 1)
		assert.Equal(t, "work", list[0].Nickname)
		assert.Equal(t, session.ModePersistent, list[0].Mode)
		assert.Equal(t, session.StateOldHost, list[0].State)
		assert.True(t, created.Equal(list[0].Created))
	})

	t.Run("reads the registry with no server", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		list, err := listSessions()
		require.NoError(t, err)
		assert.Empty(t, list)
	})

	t.Run("reads the registry when the lock file's server is gone", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		require.NoError(t, src.WriteLockFile(1, deadPID(t), "tok", "http"))
		list, err := listSessions()
		require.NoError(t, err)
		assert.Empty(t, list)
	})

	t.Run("fails when the server is running but doesn't answer", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		require.NoError(t, src.WriteLockFile(1, os.Getpid(), "tok", "http"))
		_, err := listSessions()
		assert.ErrorContains(t, err, "couldn't ask the b3tty server")
	})
}

func TestKillSession(t *testing.T) {
	t.Run("asks the running server and waits for the exit code", func(t *testing.T) {
		sessionServer(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, http.MethodDelete, r.Method)
			assert.Equal(t, "/sessions/my work", r.URL.Path)
			assert.Equal(t, "1", r.URL.Query().Get("wait"))
			code := 0
			_ = json.NewEncoder(w).Encode(session.Ended{ID: "1a2b3c4d", Nickname: "my work", Ended: true, ExitCode: &code})
		})
		ended, err := killSession("my work")
		require.NoError(t, err)
		assert.Equal(t, "session 1a2b3c4d \"my work\" ended (exit code 0)", sessionEndedMessage(ended))
	})

	t.Run("passes on the server's reason for an unknown name", func(t *testing.T) {
		sessionServer(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `no running session is named "nobody"`, http.StatusNotFound)
		})
		_, err := killSession("nobody")
		assert.EqualError(t, err, `no running session is named "nobody"`)
	})

	t.Run("an unknown name with no server is an error", func(t *testing.T) {
		t.Setenv("HOME", t.TempDir())
		_, err := killSession("nobody")
		assert.EqualError(t, err, `no session is named "nobody"`)
	})
}

func TestSessionEndedMessage(t *testing.T) {
	code := func(n int) *int { return &n }
	for _, c := range []struct {
		e    session.Ended
		want string
	}{
		{session.Ended{ID: "1a2b3c4d", Ended: true, ExitCode: code(0)}, "session 1a2b3c4d ended (exit code 0)"},
		{session.Ended{ID: "1a2b3c4d", Ended: true, ExitCode: code(7)}, "session 1a2b3c4d ended (exit code 7)"},
		{session.Ended{ID: "1a2b3c4d", Ended: true, ExitCode: code(-1)}, "session 1a2b3c4d ended (killed by a signal)"},
		{session.Ended{ID: "1a2b3c4d", Nickname: "w", Ended: true}, `session 1a2b3c4d "w" ended (exit code unknown)`},
		{session.Ended{ID: "1a2b3c4d", Ended: true, AlreadyGone: true}, "session 1a2b3c4d had already ended (exit code unknown); removed its registry file"},
		{session.Ended{ID: "1a2b3c4d"}, "session 1a2b3c4d was told to end but hasn't yet"},
	} {
		assert.Equal(t, c.want, sessionEndedMessage(c.e))
	}
	assert.Equal(t, "older version", sessionStateLabel(session.StateOldHost))
	assert.Equal(t, "not responding", sessionStateLabel(session.StateNotResponding))
	assert.Equal(t, "detached", sessionStateLabel(session.StateDetached))
}
