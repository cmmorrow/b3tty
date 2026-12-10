package src

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cmmorrow/b3tty/src/logger"
)

// The session registry is one JSON file per live session, quick or
// persistent, at ~/.config/b3tty/sessions/<id>.json next to its socket.
// Listing the directory gives the set of sessions a server start has to
// reconnect to (session_scan.go). Only the server writes these files; the
// host is the source of truth for everything live (nickname, size,
// attached), which comes from its hello reply and is never stored here.

// SESSION_RECORD_VERSION is the registry file format version. A file with
// any other version is left alone and skipped with a warning.
const SESSION_RECORD_VERSION = 1

// SESSIONS_DIR_NAME is the registry directory under ~/.config/b3tty, also
// the default socket directory (sessionSocketPlacement).
const SESSIONS_DIR_NAME = "sessions"

// maxSessionRecordSize caps a registry file read; a real one is a few
// hundred bytes.
const maxSessionRecordSize = 64 << 10

// sessionRecordTempPrefix starts the name of a registry file being
// written. The startup scan removes any left behind by a crash.
const sessionRecordTempPrefix = ".tmp-"

// ErrUnknownRecordVersion is returned for a registry file written in a
// format this binary doesn't know, such as by a newer b3tty.
var ErrUnknownRecordVersion = errors.New("unknown session record version")

// SessionRecord is one registry file.
type SessionRecord struct {
	Version int         `json:"version"`
	ID      string      `json:"id"`
	Mode    SessionMode `json:"mode"`
	// Socket is stored because it may not be in the registry directory
	// (see sessionSocketPlacement).
	Socket string `json:"socket"`
	PID    int    `json:"pid"`
	// CreatedAt is in Unix seconds.
	CreatedAt int64 `json:"created_at"`
	// Token is a persistent session's own token for its URL. It never
	// reaches the host.
	Token string `json:"token,omitempty"`
}

// SessionRegistryDir is the default registry directory,
// ~/.config/b3tty/sessions. It is not created.
func SessionRegistryDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, DOT_CONFIG_PATH, B3TTY_CONFIG_PATH, SESSIONS_DIR_NAME), nil
}

func sessionRecordPath(dir, id string) string {
	return filepath.Join(dir, id+".json")
}

// writeSessionRecord writes rec to dir/<id>.json, creating dir (0700) if
// needed. It writes a 0600 temp file and renames it into place, so a
// reader sees either the old file or the whole new one.
func writeSessionRecord(dir string, rec SessionRecord) error {
	if !ValidSessionID(rec.ID) {
		return fmt.Errorf("invalid session id %q", rec.ID)
	}
	rec.Version = SESSION_RECORD_VERSION
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if err := ensurePrivateDir(dir); err != nil {
		return fmt.Errorf("write session record %s: %w", rec.ID, err)
	}
	// CreateTemp makes the file 0600.
	f, err := os.CreateTemp(dir, sessionRecordTempPrefix+rec.ID+"-*")
	if err != nil {
		return fmt.Errorf("write session record %s: %w", rec.ID, err)
	}
	tmp := f.Name()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, sessionRecordPath(dir, rec.ID))
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write session record %s: %w", rec.ID, err)
	}
	return nil
}

// readSessionRecord reads and validates the registry file at path, whose
// name must be <id>.json for the id inside it. An unknown version fails
// with ErrUnknownRecordVersion, anything malformed with an error naming
// the problem.
func readSessionRecord(path string) (SessionRecord, error) {
	f, err := os.Open(path)
	if err != nil {
		return SessionRecord{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSessionRecordSize+1))
	if err != nil {
		return SessionRecord{}, err
	}
	if len(data) > maxSessionRecordSize {
		return SessionRecord{}, fmt.Errorf("%s: larger than %d bytes", path, maxSessionRecordSize)
	}
	// The version first, so a newer format with fields this binary doesn't
	// know reports its version rather than an unknown field.
	var probe struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return SessionRecord{}, fmt.Errorf("%s: %w", path, err)
	}
	if probe.Version != SESSION_RECORD_VERSION {
		return SessionRecord{}, fmt.Errorf("%s: %w %d (this b3tty reads version %d)", path, ErrUnknownRecordVersion, probe.Version, SESSION_RECORD_VERSION)
	}
	var rec SessionRecord
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return SessionRecord{}, fmt.Errorf("%s: %w", path, err)
	}
	stem := strings.TrimSuffix(filepath.Base(path), ".json")
	switch {
	case !ValidSessionID(rec.ID):
		return SessionRecord{}, fmt.Errorf("%s: invalid session id %q", path, rec.ID)
	case rec.ID != stem:
		return SessionRecord{}, fmt.Errorf("%s: holds session %s", path, rec.ID)
	case rec.Mode != SessionQuick && rec.Mode != SessionPersistent:
		return SessionRecord{}, fmt.Errorf("%s: invalid mode %v", path, rec.Mode)
	case !filepath.IsAbs(rec.Socket):
		return SessionRecord{}, fmt.Errorf("%s: socket %q is not an absolute path", path, rec.Socket)
	case rec.PID <= 0:
		return SessionRecord{}, fmt.Errorf("%s: invalid pid %d", path, rec.PID)
	}
	return rec, nil
}

// removeSessionRecord deletes session id's registry file; a missing file
// is not an error.
func removeSessionRecord(dir, id string) error {
	if err := os.Remove(sessionRecordPath(dir, id)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// removeStaleSocket deletes the socket a dead host left behind. Anything
// at path that isn't a socket is left alone.
func removeStaleSocket(path string) {
	fi, err := os.Lstat(path)
	if err != nil || fi.Mode().Type() != os.ModeSocket {
		return
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Warnf("remove stale session socket %s: %v", path, err)
	}
}

// newSessionRecord describes a session the manager has just started.
func newSessionRecord(info SessionInfo, token string) SessionRecord {
	created := info.CreatedAt
	if created.IsZero() {
		created = time.Now()
	}
	return SessionRecord{
		Version:   SESSION_RECORD_VERSION,
		ID:        info.ID,
		Mode:      info.Mode,
		Socket:    info.Socket,
		PID:       info.PID,
		CreatedAt: created.Unix(),
		Token:     token,
	}
}
