//go:build linux || darwin

package interruption

import (
	"context"
	"syscall"
	"testing"
)

func TestNotify(t *testing.T) {
	for signal, want := range map[syscall.Signal]int{
		syscall.SIGHUP: 129, syscall.SIGINT: 130, syscall.SIGTERM: 143,
	} {
		ctx, stop := Notify()
		if status, ok := ExitStatus(ctx); ok {
			t.Fatalf("status %d before a signal", status)
		}
		if err := syscall.Kill(syscall.Getpid(), signal); err != nil {
			t.Fatal(err)
		}
		<-ctx.Done()
		if got, ok := Signal(ctx); !ok || got != signal {
			t.Errorf("signal %v, %t; want %v", got, ok, signal)
		}
		if got, ok := ExitStatus(ctx); !ok || got != want {
			t.Errorf("status %d, %t; want %d", got, ok, want)
		}
		if ctx.Err() != context.Canceled {
			t.Error(ctx.Err())
		}
		stop()
	}
}

func TestStopIsNotAnInterruption(t *testing.T) {
	ctx, stop := Notify()
	stop()
	<-ctx.Done()
	if status, ok := ExitStatus(ctx); ok {
		t.Fatalf("stop reported status %d", status)
	}
}
