package src

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/cmmorrow/b3tty/src/logger"
)

// REMOTE_SESSION_ATTACH_TIMEOUT bounds how long Attach waits for a host's
// attached reply.
const REMOTE_SESSION_ATTACH_TIMEOUT = 10 * time.Second

// REMOTE_SESSION_WRITE_TIMEOUT bounds one frame written to a host. A host
// that can't take a frame in that time is treated as hung and its
// connection is closed.
const REMOTE_SESSION_WRITE_TIMEOUT = 10 * time.Second

// RemoteSession is a Session whose pty lives in a session host process. It
// speaks the session protocol (session_protocol.go) over one connection to
// the host, which one goroutine reads for the session's whole life: the
// host closes a connection that stops reading.
type RemoteSession struct {
	id    string
	hello HelloReplyMsg
	conn  net.Conn
	enc   *SessionEncoder

	sendMu   sync.Mutex // serializes frames with their write deadline
	attachMu sync.Mutex // one Attach at a time

	mu      sync.Mutex // guards out, pending and closing
	out     io.Writer
	pending *remoteAttach
	closing bool

	done     chan struct{}
	exitCode int
	exited   bool // the host sent exited; set before done is closed
}

// remoteAttach is an Attach waiting for the host's attached reply.
type remoteAttach struct {
	w     io.Writer
	reply chan remoteAttachReply
}

type remoteAttachReply struct {
	replay    []byte
	altScreen bool
	err       error
}

// DialRemoteSession connects to the host listening on socket and does the
// hello. A host speaking another protocol version returns its hello reply
// (for its pid and id) with an error that satisfies IsVersionMismatch; the
// connection is closed, since the two can't talk, so such a host can only
// be killed by pid.
func DialRemoteSession(socket string) (*RemoteSession, HelloReplyMsg, error) {
	return dialRemoteSession(socket, SESSION_HOST_START_TIMEOUT)
}

// dialRemoteSession is DialRemoteSession with a timeout for the connect
// and the hello together.
func dialRemoteSession(socket string, timeout time.Duration) (*RemoteSession, HelloReplyMsg, error) {
	conn, err := net.DialTimeout("unix", socket, timeout)
	if err != nil {
		return nil, HelloReplyMsg{}, err
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	hello, err := SessionHandshake(NewSessionEncoder(conn), NewSessionDecoder(conn))
	if err != nil {
		_ = conn.Close()
		return nil, hello, err
	}
	_ = conn.SetDeadline(time.Time{})
	return newRemoteSession(conn, hello), hello, nil
}

// newRemoteSession wraps a connection that has completed the hello, such as
// SpawnedHost.Conn, and starts reading it.
func newRemoteSession(conn net.Conn, hello HelloReplyMsg) *RemoteSession {
	s := &RemoteSession{
		id:       hello.ID,
		hello:    hello,
		conn:     conn,
		enc:      NewSessionEncoder(conn),
		done:     make(chan struct{}),
		exitCode: -1,
	}
	go s.readLoop()
	return s
}

func (s *RemoteSession) ID() string { return s.id }

// Hello is the host's hello reply from when the session connected.
func (s *RemoteSession) Hello() HelloReplyMsg { return s.hello }

// send writes one frame. A failed write may leave a partial frame behind,
// so it closes the connection, which ends the session's read loop.
func (s *RemoteSession) send(msg SessionMessage) error {
	select {
	case <-s.done:
		return fmt.Errorf("session %s: %w", s.id, os.ErrClosed)
	default:
	}
	s.sendMu.Lock()
	defer s.sendMu.Unlock()
	_ = s.conn.SetWriteDeadline(time.Now().Add(REMOTE_SESSION_WRITE_TIMEOUT))
	if err := s.enc.Send(msg); err != nil {
		_ = s.conn.Close()
		if errors.Is(err, net.ErrClosed) {
			return fmt.Errorf("session %s: %w", s.id, os.ErrClosed)
		}
		return fmt.Errorf("session %s: %w", s.id, err)
	}
	return nil
}

// Write sends input to the pty, in frames no larger than MaxFramePayload.
func (s *RemoteSession) Write(p []byte) (int, error) {
	n := 0
	for n < len(p) {
		chunk := p[n:min(len(p), n+MaxFramePayload)]
		if err := s.send(InputMsg(chunk)); err != nil {
			return n, err
		}
		n += len(chunk)
	}
	return n, nil
}

// Resize asks the host to resize the pty. The host reports a failure
// asynchronously, which is logged.
func (s *RemoteSession) Resize(cols, rows uint16) error {
	return s.send(ResizeMsg{Cols: cols, Rows: rows})
}

// Rename sets the session's nickname in the host.
func (s *RemoteSession) Rename(nickname string) error {
	return s.send(RenameMsg{Nickname: nickname})
}

// Attach asks the host to send output here and waits for its reply. Frames
// on the connection are in order and the host sends attached before any
// output for this attach, so output after the replay goes to w, and output
// from before it to the previous target: nothing is lost or repeated.
func (s *RemoteSession) Attach(w io.Writer) ([]byte, error) {
	replay, _, err := s.AttachScreen(w)
	return replay, err
}

// AttachScreen is Attach that also reports whether the replay left the
// alternate screen on, as the host's attached reply says.
func (s *RemoteSession) AttachScreen(w io.Writer) (replay []byte, altScreen bool, err error) {
	s.attachMu.Lock()
	defer s.attachMu.Unlock()
	a := &remoteAttach{w: w, reply: make(chan remoteAttachReply, 1)}
	s.mu.Lock()
	s.pending = a
	s.mu.Unlock()
	if err := s.send(AttachMsg{}); err != nil {
		s.clearPending(a)
		return nil, false, err
	}
	timer := time.NewTimer(REMOTE_SESSION_ATTACH_TIMEOUT)
	defer timer.Stop()
	select {
	case r := <-a.reply:
		return r.replay, r.altScreen, r.err
	case <-timer.C:
		s.clearPending(a)
		return nil, false, fmt.Errorf("session %s: no reply to attach", s.id)
	}
}

func (s *RemoteSession) clearPending(a *remoteAttach) {
	s.mu.Lock()
	if s.pending == a {
		s.pending = nil
	}
	s.mu.Unlock()
}

// Detach stops delivering output here at once and tells the host to stop
// sending it.
func (s *RemoteSession) Detach() {
	s.mu.Lock()
	s.out = nil
	s.mu.Unlock()
	_ = s.send(DetachMsg{})
}

// Kill asks the host to end the session. If the host can't be reached the
// connection is closed, which also ends a quick host.
func (s *RemoteSession) Kill() error {
	if err := s.send(KillMsg{}); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// Close drops the connection without killing the session. A persistent
// host keeps running; a quick one ends, since this is its owner.
func (s *RemoteSession) Close() error {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	return s.conn.Close()
}

func (s *RemoteSession) Done() <-chan struct{} { return s.done }

// ExitCode is the code from the host's exited message, or -1 if the
// connection ended without one (the host died or was dropped).
func (s *RemoteSession) ExitCode() int {
	select {
	case <-s.done:
		return s.exitCode
	default:
		return -1
	}
}

// wasClosed reports whether Close dropped the connection on purpose.
func (s *RemoteSession) wasClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closing
}

// gotExited reports whether the host said the session ended, as opposed to
// the connection dropping. It is valid only after Done is closed.
func (s *RemoteSession) gotExited() bool {
	<-s.done
	return s.exited
}

func (s *RemoteSession) readLoop() {
	dec := NewSessionDecoder(s.conn)
	exited := false
	for {
		msg, err := dec.Next()
		if err != nil {
			if errors.Is(err, ErrMalformedPayload) {
				logger.Warnf("session %s: %v", s.id, err)
				continue
			}
			break
		}
		switch m := msg.(type) {
		case OutputMsg:
			s.deliver(m)
		case AttachedMsg:
			s.mu.Lock()
			if a := s.pending; a != nil {
				s.out = a.w
				s.pending = nil
				a.reply <- remoteAttachReply{replay: m.Replay, altScreen: m.AltScreen}
			}
			s.mu.Unlock()
		case ExitedMsg:
			s.exitCode = m.Code
			s.exited = true
			exited = true
		case ErrorMsg:
			if strings.HasPrefix(m.Message, "attach:") && s.failPending(errors.New(m.Message)) {
				continue
			}
			logger.Warnf("session %s: host: %s", s.id, m.Message)
		default:
			logger.Debugf("session %s: ignoring %s message", s.id, msg.frameType())
		}
	}
	_ = s.conn.Close()
	s.mu.Lock()
	closing := s.closing
	s.out = nil
	s.mu.Unlock()
	s.failPending(fmt.Errorf("session %s: %w", s.id, os.ErrClosed))
	// The manager logs a session that ended (SessionManager.watch).
	if !exited && !closing {
		logger.Warnf("session %s: lost the connection to its host", s.id)
	}
	close(s.done)
}

// failPending fails a waiting Attach, reporting whether there was one.
func (s *RemoteSession) failPending(err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.pending
	if a == nil {
		return false
	}
	s.pending = nil
	a.reply <- remoteAttachReply{err: err}
	return true
}

// deliver writes output to the attached target, detaching a target whose
// Write fails.
func (s *RemoteSession) deliver(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out != nil {
		if _, err := s.out.Write(p); err != nil {
			s.out = nil
		}
	}
}
