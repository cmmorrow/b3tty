// Package session runs b3tty's shells: quick sessions in the server process,
// persistent ones in a session-host process the server talks to over a Unix
// socket, and the manager, registry and startup scan that keep track of them.
package session

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/cmmorrow/b3tty/src/logger"
	"github.com/cmmorrow/b3tty/src/profile"
	"github.com/creack/pty"
)

// READ_BUFFER_SIZE is how much pty output one read takes.
const READ_BUFFER_SIZE = 4096

// Session is one shell running under a pty. terminalHandler depends only on
// this interface, so the pty can live in this process (localSession) or,
// later, in a separate session-host process.
type Session interface {
	// Write sends input to the pty.
	io.Writer
	ID() string
	Resize(cols, rows uint16) error
	// Attach makes w the session's output target, replacing any previous
	// one, and returns the output to replay first. Both happen atomically:
	// output produced after the replay was taken goes to w and nothing is
	// lost or repeated between them. If a Write to w fails, the session
	// detaches w.
	Attach(w io.Writer) (replay []byte, err error)
	// Detach stops delivering output; the session keeps running.
	Detach()
	// Kill ends the session: kills the child, then closes the pty.
	Kill() error
	// Done is closed once the child has exited and the pty is closed.
	Done() <-chan struct{}
	// ExitCode is the child's exit code, or -1 if it was ended by a signal
	// (including Kill). It is valid only after Done is closed.
	ExitCode() int
}

// Mode is how long a session lives, set when it is created.
type Mode int

const (
	// ModeQuick ends when its tab closes; it never re-attaches, so it
	// keeps no replay buffer.
	ModeQuick Mode = iota
	// ModePersistent outlives its tab and keeps recent output in an
	// outputBuffer for replay on re-attach.
	ModePersistent
)

// LocalOptions configures newLocalSession.
type LocalOptions struct {
	// ID is the session's id; empty means a new random one.
	ID      string
	Mode    Mode
	Profile profile.Profile
	// Env is the shell's environment; nil means this process's own.
	Env        []string
	Cols, Rows uint16
	// BufferSize caps a persistent session's replay buffer, in bytes;
	// 0 means DEFAULT_REPLAY_BUFFER_SIZE.
	BufferSize int
	// CommandSleep pauses before and between the profile's startup
	// commands; nil means time.Sleep.
	CommandSleep func(time.Duration)
}

// localSession is a Session whose pty and child process live in this
// process.
type localSession struct {
	id   string
	mode Mode
	cmd  *exec.Cmd
	ptmx *os.File

	mu sync.Mutex // guards out and buf
	// out is the attached output target, or nil.
	out io.Writer
	// buf holds output for replay. A persistent session always has one. A
	// quick session has one only until its first Attach, so output written
	// before the tab attaches (the first prompt, startup command echo) is
	// not lost; after that it keeps nothing.
	buf *outputBuffer

	done     chan struct{}
	exitCode int
}

// NewID returns a short random id (8 hex characters).
func NewID() (string, error) {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// newLocalSession starts the profile's shell under a pty of the given size,
// starts reading its output, and runs the profile's startup commands once.
func newLocalSession(opts LocalOptions) (*localSession, error) {
	id := opts.ID
	if id == "" {
		var err error
		if id, err = NewID(); err != nil {
			return nil, fmt.Errorf("session id: %w", err)
		}
	}
	profile := opts.Profile
	// Start the shell via /bin/sh -c so that shell flags and paths are
	// handled uniformly regardless of the configured shell binary.
	c := exec.Command("/bin/sh", "-c", profile.Shell)
	c.Env = opts.Env
	c, err := profile.ApplyToCommand(c)
	if err != nil {
		return nil, fmt.Errorf("apply profile to command: %w", err)
	}

	logger.Debugf("cols: %d", opts.Cols)
	logger.Debugf("rows: %d", opts.Rows)
	logger.Debug("starting pty....")
	ptmx, err := pty.StartWithSize(c, &pty.Winsize{Cols: opts.Cols, Rows: opts.Rows})
	if err != nil {
		return nil, fmt.Errorf("start pty: %w", err)
	}
	if ptmx, err = pollablePTY(ptmx); err != nil {
		_ = c.Process.Kill()
		_ = c.Wait()
		return nil, fmt.Errorf("start pty: %w", err)
	}

	s := &localSession{
		id:       id,
		mode:     opts.Mode,
		cmd:      c,
		ptmx:     ptmx,
		buf:      newOutputBuffer(opts.BufferSize),
		done:     make(chan struct{}),
		exitCode: -1,
	}
	go s.readLoop()
	if len(profile.Commands) > 0 {
		sleep := opts.CommandSleep
		if sleep == nil {
			sleep = time.Sleep
		}
		go s.runCommands(profile.Commands, sleep)
	}
	return s, nil
}

func (s *localSession) ID() string { return s.id }

func (s *localSession) Write(p []byte) (int, error) { return s.ptmx.Write(p) }

func (s *localSession) Resize(cols, rows uint16) error {
	return setWinsize(s.ptmx, cols, rows)
}

// setWinsize is pty.Setsize without File.Fd, which reads the descriptor
// unsynchronized and so races with a concurrent Close (Kill). The ioctl
// runs under the file's own reference instead.
func setWinsize(f *os.File, cols, rows uint16) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	ws := pty.Winsize{Rows: rows, Cols: cols}
	var errno syscall.Errno
	if err := rc.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall(syscall.SYS_IOCTL, fd, syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
	}); err != nil {
		return err
	}
	if errno != 0 {
		return errno
	}
	return nil
}

func (s *localSession) Attach(w io.Writer) ([]byte, error) {
	replay, _, err := s.AttachScreen(w)
	return replay, err
}

// AttachScreen is Attach that also reports whether the replay left the
// alternate screen on, taken atomically with the replay.
func (s *localSession) AttachScreen(w io.Writer) (replay []byte, altScreen bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf != nil {
		replay = s.buf.Bytes()
		altScreen = s.buf.AltScreen()
		if s.mode == ModeQuick {
			s.buf = nil
		}
	}
	s.out = w
	return replay, altScreen, nil
}

func (s *localSession) Detach() {
	s.mu.Lock()
	s.out = nil
	s.mu.Unlock()
}

// AltScreen reports whether the output so far left the alternate screen on.
// It is always false for a quick session.
func (s *localSession) AltScreen() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf != nil && s.buf.AltScreen()
}

// Kill kills the child process, then closes the pty master. Both are
// needed. The child may not be the only process on the terminal: /bin/sh -c
// forks rather than execs on some systems (dash), and jobs the shell started
// hold the slave too, so killing the child alone doesn't close the slave.
// Closing the master hangs up the slave, which sends SIGHUP to what runs on
// it and makes a pending master-side Read return, so readLoop ends. On Linux
// that relies on the master being in the poller (pollablePTY): a blocking
// Read defers Close until it returns. Elsewhere the master is blocking and
// Close doesn't interrupt the Read (observed on macOS), but killing the
// child, the session leader, revokes the terminal there, which does.
func (s *localSession) Kill() error {
	err := s.cmd.Process.Kill()
	_ = s.ptmx.Close() // Best effort.
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func (s *localSession) Done() <-chan struct{} { return s.done }

func (s *localSession) ExitCode() int {
	select {
	case <-s.done:
		return s.exitCode
	default:
		return -1
	}
}

// readLoop reads the pty until it closes, whether or not anything is
// attached: a pty nobody reads fills the kernel buffer and blocks the shell.
func (s *localSession) readLoop() {
	buf := make([]byte, READ_BUFFER_SIZE)
	for {
		n, err := s.ptmx.Read(buf)
		logger.Debugf("bytes read from buffer: %d", n)
		if err != nil {
			switch {
			case errors.Is(err, io.EOF):
				logger.Info("terminal session closed")
			case errors.Is(err, os.ErrClosed):
				// Kill closed the master.
				logger.Debug("terminal session killed")
			default:
				logger.Errorf("pty read: %v", err)
			}
			_ = s.Kill()
			_ = s.cmd.Wait()
			if s.cmd.ProcessState != nil {
				s.exitCode = s.cmd.ProcessState.ExitCode()
			}
			close(s.done)
			return
		}
		s.deliver(buf[:n])
	}
}

// deliver appends output to the replay buffer and writes it to the attached
// target, detaching a target whose Write fails.
func (s *localSession) deliver(p []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.buf != nil {
		_, _ = s.buf.Write(p)
	}
	if s.out != nil {
		if _, err := s.out.Write(p); err != nil {
			s.out = nil
		}
	}
}

// runCommands writes the profile's startup commands to the pty, after a
// pause for the shell to start and with a short pause between commands.
func (s *localSession) runCommands(commands []string, sleep func(time.Duration)) {
	sleep(time.Second * 1)
	for _, command := range commands {
		select {
		case <-s.done:
			return
		default:
		}
		if _, err := s.Write(formatCommand(command)); err != nil {
			if errors.Is(err, os.ErrClosed) {
				logger.Debugf("write to pty: %v", err)
			} else {
				logger.Errorf("write to pty: %v", err)
			}
			_ = s.Kill()
			return
		}
		sleep(time.Millisecond * 200)
	}
}

// formatCommand trims surrounding whitespace from command and appends a newline,
// producing bytes ready to write directly to a pty.
func formatCommand(command string) []byte {
	return []byte(strings.TrimSpace(command) + "\n")
}
