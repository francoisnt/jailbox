//go:build darwin

package forwardclient

import (
	"os"
	"os/signal"
	"syscall"
	"time"
)

// The forwarding client ships only for Linux. Native Darwin tests exercise
// the stream and ordinary interrupt behavior without a container.
func terminate(sig syscall.Signal) {
	signal.Reset(sig)
	_ = syscall.Kill(os.Getpid(), sig)
	time.Sleep(100 * time.Millisecond)
}
