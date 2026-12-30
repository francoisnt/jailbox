package gitrelay

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/unix"
)

func TestDrainReportsInspectionFailureAndWaitsForCertainty(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	lock, err := state.CacheLock(context.Background(), MirrorCache, "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	checks, pauses := 0, 0
	drainRelayGroup(1234, lock, nil, func(int) (bool, error) {
		checks++
		if checks <= 2 {
			// Failure is not evidence that the group is dead.
			return false, errors.New("private host diagnostic")
		}
		return false, nil
	}, func(int) {}, func(delay time.Duration) {
		pauses++
		if delay < time.Second {
			t.Errorf("inspection failure retried too quickly: %s", delay)
		}
		_, err := readShutdownStatus(lock)
		if err == nil || !strings.Contains(err.Error(), "1234") ||
			strings.Contains(err.Error(), "private host diagnostic") {
			t.Errorf("unexpected shutdown status: %v", err)
		}
	})
	if checks != 3 || pauses != 2 {
		t.Fatalf("drain returned before a successful check: %d checks, %d pauses", checks, pauses)
	}
	if message, err := readShutdownStatus(lock); message != "" || err != nil {
		t.Fatalf("shutdown status not cleared: %q, %v", message, err)
	}
}

func TestShutdownStatusVisibleToLifecycleAndMirrorWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := testStateLayout(t, t.TempDir())
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		admission, err := BeginTransfer(ctx, state.root)
		if err != nil {
			t.Fatal(err)
		}
		defer admission.Close()
		holder, err := state.CacheLock(ctx, MirrorCache, "origin", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer holder.Close()

		// A disposable fixture models the status recorded by a cancelled
		// operation. No real unkillable process or broken system is needed.
		writeShutdownStatus(holder, shutdownWaiting, 1234)
		notices := make(chan string, 4)
		lifecycleDone := make(chan error, 1)
		go func() {
			lock, err := state.quiesce(ctx, noticeWriter{notices})
			if lock != nil {
				lock.Close()
			}
			lifecycleDone <- err
		}()
		mirrorDone := make(chan error, 1)
		go func() {
			lock, err := state.CacheLock(ctx, MirrorCache, "origin", func(message string) {
				notices <- message
			})
			if lock != nil {
				lock.Close()
			}
			mirrorDone <- err
		}()
		for count := 0; count < 2; {
			select {
			case message := <-notices:
				// The general wait notice precedes advisory status lookup.
				if message == "" || strings.Contains(message, "waiting for active Git relay operations") {
					continue
				}
				if !strings.Contains(message, "process group 1234 to stop") {
					t.Fatalf("unexpected wait notice: %q", message)
				}
				count++
			case <-ctx.Done():
				t.Fatal("no shutdown wait notice")
			}
		}

		// Both waiters must fail explicitly, without releasing the owner's lock.
		writeShutdownStatus(holder, shutdownUnverified, 1234)
		for _, done := range []chan error{mirrorDone, lifecycleDone} {
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), "cannot verify") {
					t.Fatalf("inspection failure was not reported: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("waiter did not report the inspection failure")
			}
		}
		short, stop := context.WithTimeout(ctx, 100*time.Millisecond)
		defer stop()
		if lock, err := state.CacheLock(short, MirrorCache, "origin", nil); !errors.Is(err, context.DeadlineExceeded) {
			if lock != nil {
				lock.Close()
			}
			t.Fatalf("waiter released the active owner's mirror lock: %v", err)
		}
		// A stale diagnostic left after a process exits must not prevent recovery.
		holder.Close()
		admission.Close()
		if message, err := state.transferShutdownStatus(unix.Flock); message != "" || err != nil {
			t.Fatalf("stale status reported: %q, %v", message, err)
		}
		lock, err := state.quiesce(ctx, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		lock.Close()
	})
}

type noticeWriter struct{ messages chan<- string }

func (writer noticeWriter) Write(data []byte) (int, error) {
	writer.messages <- string(data)
	return len(data), nil
}

// Even if inspection finds no live group member, the supervisor must wait
// for the leader's exit notification before it can finish its cancellation.
func TestDrainReportsStalledLeader(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		state := testStateLayout(t, t.TempDir())
		lock, err := state.CacheLock(context.Background(), MirrorCache, "origin", nil)
		if err != nil {
			t.Fatal(err)
		}
		defer lock.Close()
		exited := make(chan error, 1)
		pauses := 0
		err = drainRelayGroup(1234, lock, exited, func(int) (bool, error) {
			return false, nil
		}, func(int) {}, func(delay time.Duration) {
			pauses++
			switch pauses {
			case 1:
				// Model a leader that cannot exit within the notice period.
				time.Sleep(lockWaitNotice)
			case 2:
				message, err := readShutdownStatus(lock)
				if err != nil || !strings.Contains(message, "process group 1234 to stop") {
					t.Errorf("stalled leader not reported: %q, %v", message, err)
				}
				if delay < time.Second {
					t.Errorf("stalled leader polled too quickly: %s", delay)
				}
				exited <- nil
			default:
				t.Fatal("did not finish draining after leader exited")
			}
		})
		if err != nil || pauses != 2 {
			t.Fatalf("drain ignored leader or did not complete: %d pauses, %v", pauses, err)
		}
	})
}

func TestTransferShutdownStatusSkipsEmptyLocks(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	for _, remote := range []string{"idle", "active", "stale"} {
		lock, err := state.CacheLock(context.Background(), MirrorCache, remote, nil)
		if err != nil {
			t.Fatal(err)
		}
		switch remote {
		case "active":
			defer lock.Close() // Empty, but held by a normal operation.
		case "stale":
			writeShutdownStatus(lock, shutdownUnverified, 1234)
			lock.Close()
		default:
			lock.Close() // Empty and idle.
		}
	}

	attempts := 0
	message, err := state.transferShutdownStatus(func(fd, mode int) error {
		attempts++
		return unix.Flock(fd, mode)
	})
	if message != "" || err != nil || attempts != 1 {
		t.Fatalf("expected only the stale note to be checked: %q, %v, %d lock attempts", message, err, attempts)
	}
}
