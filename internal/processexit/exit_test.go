//go:build linux || darwin

package processexit

import (
	"context"
	"os/exec"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Wait must report exit without reaping: the exited process keeps its
// ID until command.Wait, so a group signal sent in between cannot reach another group.
func TestWaitLeavesProcessUnreaped(t *testing.T) {
	for _, delay := range []time.Duration{0, 100 * time.Millisecond} {
		command := exec.Command("/bin/sh", "-c", "exit 7")
		if err := command.Start(); err != nil {
			t.Fatal(err)
		}
		// With a delay, the process has already exited before the watch starts.
		time.Sleep(delay)
		if err := Wait(command.Process.Pid); err != nil {
			t.Fatalf("delay %v: %v", delay, err)
		}
		if err := unix.Kill(command.Process.Pid, 0); err != nil {
			t.Fatalf("delay %v: exited process was reaped early: %v", delay, err)
		}
		if err := command.Wait(); command.ProcessState == nil || command.ProcessState.ExitCode() != 7 {
			t.Fatalf("delay %v: wait after exit: %v", delay, err)
		}
		if _, err := unix.Wait4(command.Process.Pid, nil, unix.WNOHANG, nil); err != unix.ECHILD {
			t.Fatalf("second reap: %v", err)
		}
	}
}

func TestWaitContextJoinsSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.Command("/bin/sh", "-c", "exec sleep 10")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	sent, release := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		err := WaitContext(ctx, pid, func() error {
			signalErr := cmd.Process.Kill()
			close(sent)
			<-release
			return signalErr
		})
		cmd.Wait()
		done <- err
	}()
	cancel()
	<-sent
	// The leader has exited but the callback is still running.
	if err := Wait(pid); err != nil {
		t.Error(err)
	}
	select {
	case err := <-done:
		close(release)
		t.Fatal("reaped before signal callback returned", err)
	case <-time.After(25 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != context.Canceled {
		t.Fatal(err)
	}
	if _, err := unix.Wait4(pid, nil, unix.WNOHANG, nil); err != unix.ECHILD {
		t.Fatal("leader not reaped", err)
	}
}

func TestWaitContextStopsSignal(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if err := WaitContext(ctx, cmd.Process.Pid, func() error { t.Error("late signal"); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	cancel()
}
