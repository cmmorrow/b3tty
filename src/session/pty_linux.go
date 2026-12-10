package session

import (
	"os"
	"syscall"
)

// pollablePTY returns the pty master f as a file in the runtime's poller,
// closing f. pty.StartWithSize leaves the master in blocking mode (it calls
// File.Fd), and a blocking Read can't be interrupted: Close then waits for
// the Read to return before it closes the descriptor. On Linux that Read
// returns only once every holder of the slave has closed it, and the kernel
// doesn't revoke a terminal when its session leader dies, so a process that
// outlives the shell (a forked inner shell, a job that ignores SIGHUP) kept
// Kill from closing the master and readLoop, the session and its host from
// ever ending. A master in the poller closes at once, which hangs up the
// slave (SIGHUP to the session, EIO to every reader), like a terminal
// window closing.
//
// Only Resize may reach the descriptor afterwards, and only through
// SyscallConn (setWinsize): File.Fd would put it back in blocking mode.
func pollablePTY(f *os.File) (*os.File, error) {
	syscall.ForkLock.RLock()
	fd, err := syscall.Dup(int(f.Fd()))
	if err == nil {
		syscall.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		_ = f.Close()
		return nil, err
	}
	_ = f.Close()
	// O_NONBLOCK belongs to the open file description, shared with the
	// closed duplicate. os.NewFile registers a non-blocking descriptor with
	// the poller.
	if err := syscall.SetNonblock(fd, true); err != nil {
		_ = syscall.Close(fd)
		return nil, err
	}
	return os.NewFile(uintptr(fd), f.Name()), nil
}
