package src

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cmmorrow/b3tty/src/auth"
	"github.com/cmmorrow/b3tty/src/logger"
)

// The startup scan (ScanRegistry) reconnects a new server to the sessions
// its predecessor left running, using the registry (session_registry.go):
// it says hello on each recorded socket and adopts the hosts that answer,
// lists the ones that can only be killed, and deletes the files of hosts
// that are gone.

// SESSION_SCAN_HELLO_TIMEOUT bounds the hello to one recorded host. A host
// that accepts but doesn't answer in time is treated as not responding.
const SESSION_SCAN_HELLO_TIMEOUT = 2 * time.Second

// UNREACHABLE_SESSION_POLL_INTERVAL is how often a kill-only session's pid
// is checked, so it leaves the list once its host is gone.
const UNREACHABLE_SESSION_POLL_INTERVAL = 2 * time.Second

// ErrSessionKillOnly is returned for an operation other than Kill on a
// session whose host can't be talked to.
var ErrSessionKillOnly = errors.New("session can only be killed")

// SessionState is a session's state for the session list.
type SessionState string

const (
	SessionAttached  SessionState = "attached"
	SessionDetached  SessionState = "detached"
	SessionNotResp   SessionState = "not-responding"
	SessionOldHost   SessionState = "needs-old-version"
	sessionStateNone SessionState = ""
)

// hostProcessState is what checkHostProcess found at a recorded pid.
type hostProcessState int

const (
	hostProcessGone  hostProcessState = iota // no such process
	hostProcessOther                         // some other process reused the pid
	hostProcessHost                          // b3tty session-host for this id
)

// checkHostProcess is checkHostProcessWith the platform's processArgs.
func checkHostProcess(pid int, id string) hostProcessState {
	return checkHostProcessWith(processArgs, pid, id)
}

// checkHostProcessWith reports whether pid is alive and is the session host
// for id, judged by its arguments as readArgs reports them. Hosts run as
// this user, so a pid owned by another one is some other process. If the
// arguments can't be read the process is assumed to be the host: listing a
// stranger as "not responding" is better than leaving a hung shell
// unlisted.
func checkHostProcessWith(readArgs func(pid int) ([]string, error), pid int, id string) hostProcessState {
	if pid <= 0 {
		return hostProcessGone
	}
	switch err := syscall.Kill(pid, 0); {
	case errors.Is(err, syscall.ESRCH):
		return hostProcessGone
	case errors.Is(err, syscall.EPERM):
		return hostProcessOther
	}
	args, err := readArgs(pid)
	if err != nil {
		if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
			return hostProcessGone
		}
		logger.Debugf("session %s: can't read the arguments of pid %d: %v", id, pid, err)
		return hostProcessHost
	}
	if isSessionHostArgs(args, id) {
		return hostProcessHost
	}
	return hostProcessOther
}

// processAlive reports whether pid exists, including one owned by another
// user.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

// sessionHostArgID returns the --id given to a `session-host` command line.
func sessionHostArgID(args []string) (string, bool) {
	for i, a := range args {
		if a != "session-host" {
			continue
		}
		rest := args[i+1:]
		for j, r := range rest {
			if v, ok := strings.CutPrefix(r, "--id="); ok {
				return v, true
			}
			if r == "--id" && j+1 < len(rest) {
				return rest[j+1], true
			}
		}
		return "", false
	}
	return "", false
}

// isSessionHostArgs reports whether args are `… session-host --id <id>`.
func isSessionHostArgs(args []string, id string) bool {
	got, ok := sessionHostArgID(args)
	return ok && got == id
}

// unreachableSession stands in for a session whose host is alive but
// can't be talked to: it doesn't answer (not responding), or it speaks
// another protocol version. It can only be killed, by signalling its pid.
// It is done once that pid is gone or belongs to another process.
type unreachableSession struct {
	id    string
	pid   int
	sig   syscall.Signal
	check func(pid int, id string) hostProcessState

	done     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
}

func newUnreachableSession(id string, pid int, sig syscall.Signal, check func(int, string) hostProcessState, interval time.Duration) *unreachableSession {
	s := &unreachableSession{
		id: id, pid: pid, sig: sig, check: check,
		done: make(chan struct{}),
		stop: make(chan struct{}),
	}
	go s.poll(interval)
	return s
}

func (s *unreachableSession) poll(interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			if s.check(s.pid, s.id) != hostProcessHost {
				close(s.done)
				return
			}
		}
	}
}

func (s *unreachableSession) ID() string { return s.id }

func (s *unreachableSession) Write([]byte) (int, error) { return 0, s.killOnly() }

func (s *unreachableSession) Resize(uint16, uint16) error { return s.killOnly() }

func (s *unreachableSession) Attach(io.Writer) ([]byte, error) { return nil, s.killOnly() }

func (s *unreachableSession) Detach() {}

func (s *unreachableSession) killOnly() error {
	return fmt.Errorf("session %s: %w", s.id, ErrSessionKillOnly)
}

// Kill signals the host's pid, after checking it is still the host.
func (s *unreachableSession) Kill() error {
	if s.check(s.pid, s.id) != hostProcessHost {
		return nil
	}
	if err := syscall.Kill(s.pid, s.sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return fmt.Errorf("session %s: signal pid %d: %w", s.id, s.pid, err)
	}
	return nil
}

func (s *unreachableSession) Done() <-chan struct{} { return s.done }

// ExitCode is always unknown: there's no one to report it.
func (s *unreachableSession) ExitCode() int { return -1 }

// close stops watching the pid; the session is never done after it.
func (s *unreachableSession) close() { s.stopOnce.Do(func() { close(s.stop) }) }

// scanOutcome is what the startup scan did with one registry file.
type scanOutcome string

const (
	scanAdopted       scanOutcome = "adopted"
	scanQuickEnded    scanOutcome = "quick session ended"
	scanOldVersion    scanOutcome = "needs old version, kill only"
	scanNotResponding scanOutcome = "not responding, kill only"
	scanEndedWhenDown scanOutcome = "ended while server was down"
	scanOtherProcess  scanOutcome = "pid reused by another process"
	scanSkipped       scanOutcome = "skipped"
)

// ScanRegistry reconnects to the sessions in the registry directory. Run
// it once, before the server accepts connections. For each registry file:
//
//   - a host that answers hello is adopted (a persistent one) or killed (a
//     quick one, which shouldn't have outlived its server);
//   - a host that answers with another protocol version is listed as
//     "needs old version, kill only";
//   - if hello fails, the recorded pid decides: gone, the file is deleted;
//     still this session's host, it is listed as "not responding, kill
//     only"; another process, the file is deleted.
//
// Unreadable files are skipped with a warning and left in place. Leftover
// temp files, and sockets with no registry file, are removed.
func (m *SessionManager) ScanRegistry() {
	m.scanRegistry()
}

func (m *SessionManager) scanRegistry() map[string]scanOutcome {
	dir := m.opts.RegistryDir
	results := make(map[string]scanOutcome)
	if dir == "" {
		return results
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Warnf("session registry: %v", err)
		}
		return results
	}
	records := make(map[string]bool)
	var sockets []string
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, sessionRecordTempPrefix):
			logger.Debugf("session registry: removing leftover temp file %s", name)
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				logger.Warnf("session registry: %v", err)
			}
		case strings.HasSuffix(name, ".json"):
			records[strings.TrimSuffix(name, ".json")] = true
		case strings.HasSuffix(name, ".sock"):
			sockets = append(sockets, name)
		}
	}
	for _, name := range sockets {
		if !records[strings.TrimSuffix(name, ".sock")] {
			logger.Debugf("session registry: removing socket %s, which has no registry file", name)
			removeStaleSocket(filepath.Join(dir, name))
		}
	}

	ids := make([]string, 0, len(records))
	for id := range records {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		rec, err := readSessionRecord(sessionRecordPath(dir, id))
		if err != nil {
			logger.Warnf("session registry: skipping %v", err)
			results[id] = scanSkipped
			continue
		}
		results[id] = m.scanRecord(rec)
	}
	return results
}

func (m *SessionManager) scanRecord(rec SessionRecord) scanOutcome {
	dir := m.opts.RegistryDir
	rs, hello, err := m.opts.Dial(rec.Socket)
	if err == nil && hello.ID != rec.ID {
		_ = rs.Close()
		err = fmt.Errorf("the host at %s is session %s", rec.Socket, hello.ID)
	}
	switch {
	case err == nil && hello.Mode == SessionQuick:
		// Its server is gone, and with it the tab that owned it.
		_ = rs.Kill()
		select {
		case <-rs.Done():
		case <-time.After(SESSION_SCAN_HELLO_TIMEOUT):
		}
		_ = rs.Close()
		m.removeRecord(rec.ID)
		logger.Infof("session %s: ended the quick session left over from the previous server", rec.ID)
		return scanQuickEnded

	case err == nil:
		info := SessionInfo{
			ID:        rec.ID,
			Mode:      hello.Mode,
			Nickname:  hello.Nickname,
			Profile:   hello.Profile,
			Socket:    rec.Socket,
			PID:       hello.PID,
			CreatedAt: hello.CreatedAt,
			Cols:      hello.Cols,
			Rows:      hello.Rows,
		}
		token := rec.Token
		if token == "" {
			// Written without one somehow; give it one so part of the
			// registry isn't unreachable by URL.
			if token, err = auth.GenerateToken(auth.TOKEN_LENGTH); err != nil {
				logger.Warnf("session %s: token: %v", rec.ID, err)
			} else if err := writeSessionRecord(dir, newSessionRecord(info, token)); err != nil {
				logger.Warnf("session %s: %v", rec.ID, err)
			}
		}
		if err := m.adopt(rs, info, token); err != nil {
			logger.Warnf("session %s: adopt: %v", rec.ID, err)
			_ = rs.Close()
			return scanSkipped
		}
		logger.Debugf("session %s: adopted persistent session %q (pid %d)", rec.ID, hello.Nickname, hello.PID)
		return scanAdopted

	case IsVersionMismatch(err):
		pid := hello.PID
		if pid <= 0 {
			pid = rec.PID
		}
		info := SessionInfo{
			ID:        rec.ID,
			Mode:      rec.Mode,
			Nickname:  hello.Nickname,
			Profile:   hello.Profile,
			Socket:    rec.Socket,
			PID:       pid,
			CreatedAt: hello.CreatedAt,
			State:     SessionOldHost,
		}
		if info.CreatedAt.IsZero() {
			info.CreatedAt = time.Unix(rec.CreatedAt, 0)
		}
		// The old host still handles SIGTERM by ending its session.
		sess := newUnreachableSession(rec.ID, pid, syscall.SIGTERM, m.opts.HostProcess, m.opts.PollInterval)
		if err := m.adopt(sess, info, rec.Token); err != nil {
			sess.close()
			logger.Warnf("session %s: %v", rec.ID, err)
			return scanSkipped
		}
		logger.Warnf("session %s: its host runs an older b3tty (%v); it can only be killed", rec.ID, err)
		return scanOldVersion
	}

	switch m.opts.HostProcess(rec.PID, rec.ID) {
	case hostProcessGone:
		logger.Infof("session %s (%s): ended while the server was down, exit code unknown", rec.ID, rec.Mode)
		removeStaleSocket(rec.Socket)
		m.removeRecord(rec.ID)
		return scanEndedWhenDown
	case hostProcessOther:
		logger.Infof("session %s (%s): ended while the server was down, exit code unknown (pid %d is now another process)", rec.ID, rec.Mode, rec.PID)
		removeStaleSocket(rec.Socket)
		m.removeRecord(rec.ID)
		return scanOtherProcess
	}
	if rec.Mode == SessionQuick {
		// No one can re-attach to it, so there's nothing to list.
		_ = syscall.Kill(rec.PID, syscall.SIGKILL)
		removeStaleSocket(rec.Socket)
		m.removeRecord(rec.ID)
		logger.Infof("session %s: killed the unresponsive quick session left over from the previous server", rec.ID)
		return scanQuickEnded
	}
	info := SessionInfo{
		ID:        rec.ID,
		Mode:      rec.Mode,
		Socket:    rec.Socket,
		PID:       rec.PID,
		CreatedAt: time.Unix(rec.CreatedAt, 0),
		State:     SessionNotResp,
	}
	// A hung host may not get to its SIGTERM handler.
	sess := newUnreachableSession(rec.ID, rec.PID, syscall.SIGKILL, m.opts.HostProcess, m.opts.PollInterval)
	if aerr := m.adopt(sess, info, rec.Token); aerr != nil {
		sess.close()
		logger.Warnf("session %s: %v", rec.ID, aerr)
		return scanSkipped
	}
	logger.Warnf("session %s: its host (pid %d) is not responding (%v); it can only be killed", rec.ID, rec.PID, err)
	return scanNotResponding
}

// reconnect handles a persistent session whose connection to its host
// dropped without an exited message while the server runs, after watch
// has taken it out of the list. A host that answers a new hello is adopted
// again; one that is alive but doesn't answer is listed as not responding,
// kill only; one that is gone is logged as ended and its file deleted. So a
// session whose host may still be running is never left unlisted.
func (m *SessionManager) reconnect(info SessionInfo, token string) {
	id := info.ID
	rs, hello, err := m.opts.Dial(info.Socket)
	if err == nil && hello.ID != id {
		_ = rs.Close()
		err = fmt.Errorf("the host at %s is session %s", info.Socket, hello.ID)
	}
	if err == nil {
		info.Nickname, info.PID, info.Cols, info.Rows = hello.Nickname, hello.PID, hello.Cols, hello.Rows
		info.ClientID, info.State = "", sessionStateNone
		if aerr := m.adopt(rs, info, token); aerr != nil {
			_ = rs.Close()
			logger.Warnf("session %s: reconnect: %v", id, aerr)
			return
		}
		logger.Infof("session %s: reconnected to its host", id)
		return
	}
	switch m.opts.HostProcess(info.PID, id) {
	case hostProcessGone, hostProcessOther:
		logger.Infof("session %s %q (%s) ended with exit code unknown at %s: lost the connection to its host",
			id, info.Nickname, info.Mode, time.Now().Format(time.RFC3339))
		removeStaleSocket(info.Socket)
		m.removeRecord(id)
		return
	}
	sig := syscall.SIGKILL
	state := SessionNotResp
	if IsVersionMismatch(err) {
		sig, state = syscall.SIGTERM, SessionOldHost
	}
	info.ClientID, info.State = "", state
	sess := newUnreachableSession(id, info.PID, sig, m.opts.HostProcess, m.opts.PollInterval)
	if aerr := m.adopt(sess, info, token); aerr != nil {
		sess.close()
		logger.Warnf("session %s: %v", id, aerr)
		return
	}
	logger.Warnf("session %s: its host (pid %d) is not responding (%v); it can only be killed", id, info.PID, err)
}
