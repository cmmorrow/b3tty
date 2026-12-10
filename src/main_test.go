package src

import (
	"os"
	"testing"

	"github.com/cmmorrow/b3tty/src/session/sessiontest"
)

// testSocketDir holds the sockets of the in-process hosts that
// newTestTerminalServer's manager starts.
var testSocketDir string

func TestMain(m *testing.M) {
	// TestTerminalHandlerRealHost re-executes this binary as a host.
	sessiontest.RunHostIfAsked()
	dir, err := os.MkdirTemp("", "b3s")
	if err != nil {
		panic(err)
	}
	testSocketDir = dir
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
