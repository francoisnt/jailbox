// Package interruption turns a terminating signal into context cancellation
// and remembers which signal caused it.
package interruption

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

type cause struct{ signal syscall.Signal }

func (c cause) Error() string { return c.signal.String() }

// Notify returns a context canceled by the first SIGHUP, SIGINT or SIGTERM.
// Later signals have no effect until stop restores their default behavior.
func Notify() (ctx context.Context, stop context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(context.Background())
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		select {
		case received := <-signals:
			cancel(cause{received.(syscall.Signal)})
		case <-ctx.Done():
		}
	}()
	return ctx, func() {
		cancel(nil)
		signal.Stop(signals)
	}
}

// Signal returns the signal that canceled ctx, if one did.
func Signal(ctx context.Context) (syscall.Signal, bool) {
	c, ok := context.Cause(ctx).(cause)
	return c.signal, ok
}

// ExitStatus returns 128 plus the signal that canceled ctx, if one did.
func ExitStatus(ctx context.Context) (int, bool) {
	received, ok := Signal(ctx)
	return 128 + int(received), ok
}
