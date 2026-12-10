package session

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testRecord(id string) Record {
	return Record{
		ID:        id,
		Mode:      ModePersistent,
		Socket:    "/tmp/b3/" + id + ".sock",
		PID:       4242,
		CreatedAt: 1795414896,
		Token:     "tok",
	}
}

func TestSessionRecord(t *testing.T) {
	t.Run("round-trips through a file", func(t *testing.T) {
		dir := t.TempDir()
		rec := testRecord("0a1b2c3d")
		require.NoError(t, writeSessionRecord(dir, rec))
		got, err := readSessionRecord(sessionRecordPath(dir, "0a1b2c3d"))
		require.NoError(t, err)
		rec.Version = RECORD_VERSION
		assert.Equal(t, rec, got)

		data, err := os.ReadFile(sessionRecordPath(dir, "0a1b2c3d"))
		require.NoError(t, err)
		var raw map[string]any
		require.NoError(t, json.Unmarshal(data, &raw))
		assert.Equal(t, "persistent", raw["mode"])
		assert.EqualValues(t, 1, raw["version"])
		assert.EqualValues(t, 1795414896, raw["created_at"])
	})

	t.Run("omits the token of a quick session", func(t *testing.T) {
		dir := t.TempDir()
		rec := testRecord("0a1b2c3d")
		rec.Mode, rec.Token = ModeQuick, ""
		require.NoError(t, writeSessionRecord(dir, rec))
		data, err := os.ReadFile(sessionRecordPath(dir, "0a1b2c3d"))
		require.NoError(t, err)
		assert.NotContains(t, string(data), "token")
	})

	t.Run("creates the directory 0700 and the file 0600", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "config", "sessions")
		require.NoError(t, writeSessionRecord(dir, testRecord("0a1b2c3d")))
		fi, err := os.Stat(dir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), fi.Mode().Perm())
		fi, err = os.Stat(sessionRecordPath(dir, "0a1b2c3d"))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
	})

	t.Run("replaces a file atomically and leaves no temp file", func(t *testing.T) {
		dir := t.TempDir()
		path := sessionRecordPath(dir, "0a1b2c3d")
		require.NoError(t, writeSessionRecord(dir, testRecord("0a1b2c3d")))

		var wg sync.WaitGroup
		stop := make(chan struct{})
		var readErr error
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if _, err := readSessionRecord(path); err != nil {
					readErr = err
					return
				}
			}
		}()
		// Each write fsyncs, which costs milliseconds on macOS: 50 writes
		// still race the reader against the rename without taking a second.
		for i := 0; i < 50; i++ {
			rec := testRecord("0a1b2c3d")
			rec.PID = 1000 + i
			rec.Token = strings.Repeat("x", i)
			require.NoError(t, writeSessionRecord(dir, rec))
		}
		close(stop)
		wg.Wait()
		require.NoError(t, readErr, "a reader never sees a partial file")

		got, err := readSessionRecord(path)
		require.NoError(t, err)
		assert.Equal(t, 1049, got.PID)
		entries, err := os.ReadDir(dir)
		require.NoError(t, err)
		require.Len(t, entries, 1)
		assert.Equal(t, "0a1b2c3d.json", entries[0].Name())
	})

	t.Run("rejects an unknown version", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "0a1b2c3d.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"version":2,"id":"0a1b2c3d","new_field":true}`), 0o600))
		_, err := readSessionRecord(path)
		assert.ErrorIs(t, err, ErrUnknownRecordVersion)
		assert.ErrorContains(t, err, "version 2")
	})

	t.Run("rejects malformed files", func(t *testing.T) {
		valid := `"version":1,"id":"0a1b2c3d","mode":"persistent","socket":"/s/0a1b2c3d.sock","pid":7,"created_at":1`
		cases := map[string]string{
			"bad JSON":         `{"version":1,`,
			"not an object":    `[1]`,
			"unknown field":    `{` + valid + `,"nickname":"x"}`,
			"bad mode":         `{"version":1,"id":"0a1b2c3d","mode":"forever","socket":"/s","pid":7}`,
			"bad id":           `{"version":1,"id":"../../x","mode":"quick","socket":"/s","pid":7}`,
			"another id":       `{"version":1,"id":"ffffffff","mode":"quick","socket":"/s","pid":7}`,
			"relative socket":  `{"version":1,"id":"0a1b2c3d","mode":"quick","socket":"s.sock","pid":7}`,
			"no pid":           `{"version":1,"id":"0a1b2c3d","mode":"quick","socket":"/s"}`,
			"wrong field type": `{"version":1,"id":"0a1b2c3d","mode":"quick","socket":"/s","pid":"7"}`,
			"too large":        `{` + valid + `,"token":"` + strings.Repeat("a", maxSessionRecordSize) + `"}`,
		}
		for name, body := range cases {
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "0a1b2c3d.json")
				require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
				_, err := readSessionRecord(path)
				require.Error(t, err)
				assert.False(t, errors.Is(err, ErrUnknownRecordVersion))
				assert.Contains(t, err.Error(), path, "the warning names the file")
			})
		}
		path := filepath.Join(t.TempDir(), "0a1b2c3d.json")
		require.NoError(t, os.WriteFile(path, []byte(`{`+valid+`}`), 0o600))
		_, err := readSessionRecord(path)
		assert.NoError(t, err, "the base case is valid")
	})

	t.Run("refuses an invalid id when writing", func(t *testing.T) {
		assert.Error(t, writeSessionRecord(t.TempDir(), testRecord("../x")))
	})

	t.Run("removing a missing file is not an error", func(t *testing.T) {
		assert.NoError(t, removeSessionRecord(t.TempDir(), "0a1b2c3d"))
	})

	t.Run("newSessionRecord stores Unix seconds", func(t *testing.T) {
		at := time.Unix(1795414896, 500)
		rec := newSessionRecord(Info{ID: "0a1b2c3d", Mode: ModeQuick, Socket: "/s", PID: 3, CreatedAt: at}, "")
		assert.Equal(t, int64(1795414896), rec.CreatedAt)
		assert.Equal(t, RECORD_VERSION, rec.Version)
	})
}
