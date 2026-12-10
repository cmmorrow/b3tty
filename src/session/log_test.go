package session

import (
	"bytes"
	"log"
	"os"
	"sync"
)

// syncBuffer wraps bytes.Buffer with a mutex guarding both Write and String:
// a goroutine left by an earlier test (a host or a manager's reconnect) may
// still be logging into whatever buffer captureLog swapped in. These copy
// the helpers of the same name in src's tests.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// captureLog redirects the standard logger to a buffer for the duration of f
// and returns everything that was logged.
func captureLog(f func()) string {
	var buf syncBuffer
	log.SetOutput(&buf)
	log.SetFlags(0)
	defer func() {
		log.SetOutput(os.Stderr) // restore default (stderr)
		log.SetFlags(log.LstdFlags)
	}()
	f()
	return buf.String()
}
