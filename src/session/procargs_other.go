//go:build !linux && !darwin

package session

import "errors"

// processArgs isn't implemented here, so a live pid is assumed to be the
// host (see checkHostProcess).
func processArgs(pid int) ([]string, error) {
	return nil, errors.New("reading another process's arguments is not supported on this platform")
}
