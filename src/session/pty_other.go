//go:build !linux

package session

import "os"

// pollablePTY returns f unchanged. Outside Linux the master stays in
// blocking mode (pty devices aren't reliably usable from kqueue), which is
// enough there: when the session leader dies the kernel revokes its
// controlling terminal, so a blocked Read on the master returns even if
// another process still holds the slave.
func pollablePTY(f *os.File) (*os.File, error) { return f, nil }
