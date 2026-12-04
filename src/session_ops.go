package src

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Session operations shared by the server and `b3tty session`. With a
// server running, the CLI goes through the session API, whose DELETE
// /sessions/<name>?wait=1 ends in SessionManager.KillAndWait. With none, it
// works on the registry directly (ListRegistrySessions,
// KillRegistrySession), judging each recorded host the way the startup
// scan does (session_scan.go) but changing nothing except the session it
// is told to kill: listing deletes no files and kills no hosts.

// SESSION_KILL_WAIT bounds how long a kill waits for the session to end.
const SESSION_KILL_WAIT = 5 * time.Second

// SESSION_TERM_GRACE is how long a host signalled with SIGTERM gets to
// exit before it is sent SIGKILL.
const SESSION_TERM_GRACE = 2 * time.Second

// SessionEnded is the outcome of killing a session: the API's answer to
// DELETE /sessions/<name>?wait=1, and what KillRegistrySession returns.
type SessionEnded struct {
	ID       string `json:"id"`
	Nickname string `json:"nickname"`
	// Ended is false when the session was told to end but hadn't by the
	// time the wait ran out.
	Ended bool `json:"ended"`
	// ExitCode is the shell's exit code, -1 for a signal, or nil when no
	// one could learn it (a host that was signalled by pid, or was gone).
	ExitCode *int `json:"exitCode"`
	// AlreadyGone is set when the host had already ended before the kill,
	// and the kill only removed its registry file.
	AlreadyGone bool `json:"alreadyGone,omitempty"`
}

// KillAndWait kills session id, as Kill, and waits up to timeout for it
// to be removed, so the caller can report its exit code.
func (m *SessionManager) KillAndWait(id string, timeout time.Duration) (SessionEnded, error) {
	ms, err := m.get(id)
	if err != nil {
		return SessionEnded{}, err
	}
	m.mu.Lock()
	res := SessionEnded{ID: id, Nickname: ms.info.Nickname}
	m.mu.Unlock()
	if err := ms.sess.Kill(); err != nil {
		return res, err
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case <-ms.removed:
	case <-t.C:
		return res, nil
	}
	switch s := ms.sess.(type) {
	case *RemoteSession:
		if s.gotExited() {
			code := s.ExitCode()
			res.ExitCode = &code
		} else if _, _, listed := m.Get(id); listed {
			// The connection dropped and watch re-adopted the host.
			return res, nil
		}
	case *unreachableSession:
	default:
		code := s.ExitCode()
		res.ExitCode = &code
	}
	res.Ended = true
	return res, nil
}

// hostStatus is what a look at one recorded host found.
type hostStatus int

const (
	hostLive          hostStatus = iota // answered hello
	hostOldVersion                      // answered with another protocol version
	hostNotResponding                   // no answer, but its pid is the host
	hostGone                            // no answer, and its pid is gone or another process
)

// registryEntry is one registry file and what probing its host found.
type registryEntry struct {
	rec    SessionRecord
	status hostStatus
	hello  HelloReplyMsg
	pid    int
	err    error // why the hello failed, for hostOldVersion and worse
	// live is a live host's open connection, when probe was asked to keep
	// it.
	live *RemoteSession
}

// registryOps is the registry-side session operations, with the
// dependencies tests replace.
type registryOps struct {
	dir         string
	dial        func(socket string) (*RemoteSession, HelloReplyMsg, error)
	hostProcess func(pid int, id string) hostProcessState
	signal      func(pid int, sig syscall.Signal) error
	poll        time.Duration
	killWait    time.Duration
	termGrace   time.Duration
}

func newRegistryOps(dir string) registryOps {
	return registryOps{
		dir: dir,
		dial: func(socket string) (*RemoteSession, HelloReplyMsg, error) {
			return dialRemoteSession(socket, SESSION_SCAN_HELLO_TIMEOUT)
		},
		hostProcess: checkHostProcess,
		signal:      syscall.Kill,
		poll:        50 * time.Millisecond,
		killWait:    SESSION_KILL_WAIT,
		termGrace:   SESSION_TERM_GRACE,
	}
}

// ListRegistrySessions describes the sessions in registry directory dir
// for when no server is running, oldest first, with the states a server
// would list them in. Hosts that are gone are left out, as a server's
// startup scan would drop them; their files are left for the next server
// start or KillRegistrySession. Files that can't be read are reported in
// skipped and left in place.
func ListRegistrySessions(dir string) (list []SessionJSON, skipped []error, err error) {
	return newRegistryOps(dir).list()
}

func (o registryOps) list() ([]SessionJSON, []error, error) {
	recs, skipped, err := o.records()
	if err != nil {
		return nil, nil, err
	}
	list := make([]SessionJSON, 0, len(recs))
	for _, rec := range recs {
		e := o.probe(rec, false)
		if e.status == hostGone {
			continue
		}
		list = append(list, e.summary())
	}
	sort.Slice(list, func(i, j int) bool {
		if !list[i].Created.Equal(list[j].Created) {
			return list[i].Created.Before(list[j].Created)
		}
		return list[i].ID < list[j].ID
	})
	return list, skipped, nil
}

// records reads every registry file in the directory, sorted by id.
func (o registryOps) records() ([]SessionRecord, []error, error) {
	entries, err := os.ReadDir(o.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var recs []SessionRecord
	var skipped []error
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, sessionRecordTempPrefix) || !strings.HasSuffix(name, ".json") {
			continue
		}
		rec, err := readSessionRecord(filepath.Join(o.dir, name))
		if err != nil {
			skipped = append(skipped, err)
			continue
		}
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(i, j int) bool { return recs[i].ID < recs[j].ID })
	return recs, skipped, nil
}

// probe says hello to rec's host and, if that fails, checks its pid, as
// the startup scan does. With keep, a live host's connection is returned
// open in the entry's session; otherwise it is closed.
func (o registryOps) probe(rec SessionRecord, keep bool) (e registryEntry) {
	e = registryEntry{rec: rec, pid: rec.PID}
	rs, hello, err := o.dial(rec.Socket)
	if err == nil && hello.ID != rec.ID {
		_ = rs.Close()
		err = fmt.Errorf("the host at %s is session %s", rec.Socket, hello.ID)
	}
	e.hello, e.err = hello, err
	switch {
	case err == nil:
		e.status, e.pid = hostLive, hello.PID
		if keep {
			e.live = rs
		} else {
			_ = rs.Close()
		}
		return e
	case IsVersionMismatch(err):
		e.status = hostOldVersion
		if hello.PID > 0 {
			e.pid = hello.PID
		}
		return e
	}
	if o.hostProcess(rec.PID, rec.ID) == hostProcessHost {
		e.status = hostNotResponding
	} else {
		e.status = hostGone
	}
	return e
}

// summary describes the entry as the session API would.
func (e registryEntry) summary() SessionJSON {
	s := SessionJSON{ID: e.rec.ID, Mode: e.rec.Mode, Created: time.Unix(e.rec.CreatedAt, 0).UTC()}
	switch e.status {
	case hostLive:
		h := e.hello
		s.Mode, s.Nickname, s.Profile = h.Mode, h.Nickname, h.Profile
		s.Cols, s.Rows, s.Attached = h.Cols, h.Rows, h.Attached
		if !h.CreatedAt.IsZero() {
			s.Created = h.CreatedAt.UTC()
		}
		s.State = SessionDetached
		if h.Attached {
			s.State = SessionAttached
		}
	case hostOldVersion:
		s.Nickname, s.Profile = e.hello.Nickname, e.hello.Profile
		if !e.hello.CreatedAt.IsZero() {
			s.Created = e.hello.CreatedAt.UTC()
		}
		s.State = SessionOldHost
	default:
		s.State = SessionNotResp
	}
	return s
}

// KillRegistrySession ends the session that name (an id, or else a live
// session's nickname) names in registry directory dir, for when no server
// is running, and deletes its registry file and socket:
//
//   - a host that answers is sent kill, and its exit code is reported;
//   - one that speaks another protocol version, or doesn't answer but
//     whose pid is still its host, is sent SIGTERM, then SIGKILL after
//     SESSION_TERM_GRACE; no exit code can be learned;
//   - one that is already gone only has its files removed.
//
// A pid is signalled only while checkHostProcess confirms it is this
// session's host. A name that matches no session fails with
// ErrSessionNotFound.
func KillRegistrySession(dir, name string) (SessionEnded, error) {
	return newRegistryOps(dir).kill(name)
}

func (o registryOps) kill(name string) (SessionEnded, error) {
	rec, err := o.resolve(name)
	if err != nil {
		return SessionEnded{}, err
	}
	e := o.probe(rec, true)
	res := SessionEnded{ID: rec.ID, Nickname: e.hello.Nickname}
	switch e.status {
	case hostLive:
		rs := e.live
		_ = rs.Kill()
		t := time.NewTimer(o.killWait)
		select {
		case <-rs.Done():
		case <-t.C:
		}
		t.Stop()
		_ = rs.Close()
		<-rs.Done()
		if rs.gotExited() {
			code := rs.ExitCode()
			res.ExitCode = &code
			// The host removes its own socket as it exits; wait for it to
			// go so the cleanup below finds nothing of its.
			o.waitGone(e.pid, rec.ID, o.killWait)
			break
		}
		// The connection ended without exited, or the host ignored the
		// kill: end it by pid.
		if err := o.terminate(e.pid, rec.ID); err != nil {
			return res, err
		}
	case hostOldVersion, hostNotResponding:
		if err := o.terminate(e.pid, rec.ID); err != nil {
			return res, err
		}
	case hostGone:
		res.AlreadyGone = true
	}
	removeStaleSocket(rec.Socket)
	if err := removeSessionRecord(o.dir, rec.ID); err != nil {
		return res, fmt.Errorf("session %s: remove registry file: %w", rec.ID, err)
	}
	res.Ended = true
	return res, nil
}

// resolve finds the registry file name names: a session id with a
// registry file, or else a live host's nickname.
func (o registryOps) resolve(name string) (SessionRecord, error) {
	if name == "" {
		return SessionRecord{}, fmt.Errorf("%w: no name given", ErrSessionNotFound)
	}
	if ValidSessionID(name) {
		rec, err := readSessionRecord(sessionRecordPath(o.dir, name))
		if err == nil {
			return rec, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return SessionRecord{}, err
		}
	}
	recs, _, err := o.records()
	if err != nil {
		return SessionRecord{}, err
	}
	unnamed := 0
	for _, rec := range recs {
		e := o.probe(rec, false)
		if (e.status == hostLive || e.status == hostOldVersion) && e.hello.Nickname == name {
			return rec, nil
		}
		if e.status == hostNotResponding {
			unnamed++
		}
	}
	if unnamed > 0 {
		// Only a host knows its nickname.
		return SessionRecord{}, fmt.Errorf("%w: no session is named %q (a session that is not responding can only be named by its id)", ErrSessionNotFound, name)
	}
	return SessionRecord{}, fmt.Errorf("%w: no session is named %q", ErrSessionNotFound, name)
}

// terminate ends host pid of session id by signal: SIGTERM, then SIGKILL
// if it is still there after the grace period. Each signal goes only to a
// pid checkHostProcess still says is the host, so a pid reused by another
// process is never signalled.
func (o registryOps) terminate(pid int, id string) error {
	for _, step := range []struct {
		sig  syscall.Signal
		wait time.Duration
	}{{syscall.SIGTERM, o.termGrace}, {syscall.SIGKILL, o.killWait}} {
		if o.hostProcess(pid, id) != hostProcessHost {
			return nil
		}
		if err := o.signal(pid, step.sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("session %s: signal pid %d: %w", id, pid, err)
		}
		if o.waitGone(pid, id, step.wait) {
			return nil
		}
	}
	return fmt.Errorf("session %s: its host (pid %d) did not exit after SIGKILL", id, pid)
}

// waitGone waits up to timeout for pid to stop being session id's host.
func (o registryOps) waitGone(pid int, id string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if o.hostProcess(pid, id) != hostProcessHost {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(o.poll)
	}
}
