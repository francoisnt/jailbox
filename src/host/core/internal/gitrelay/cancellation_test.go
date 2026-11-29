package gitrelay

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Exercise the actual receive-pack, proc-receive, upstream push and
// destination hook chain, not just a generic shell child. The native Git
// fixture reaches the same Transfer supervisor as a forwarded request.
func TestCancelledPushStopsDestinationAndReleasesMirror(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	transferPID := filepath.Join(r.root, "transfer.pid")
	hookPID := filepath.Join(r.root, "destination.pid")
	t.Setenv("RELAY_TEST_TRANSFER_PID", transferPID)
	t.Setenv("RELAY_TEST_DESTINATION_PID", hookPID)
	hook := filepath.Join(r.upstream, "hooks", "pre-receive")
	// The hook refuses after a bounded wait even if the test itself fails.
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf '%s\\n' \"$$\" > \"$RELAY_TEST_DESTINATION_PID\"\nsleep 30\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(hook)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	push := gitCommand(ctx, r.git, r.state.ClonePath(), "ext", "push", "origin", "HEAD:refs/heads/cancelled")
	done := make(chan error, 1)
	go func() { done <- push.Run() }()

	readPID := func(path string) (int, bool) {
		data, err := os.ReadFile(path)
		if err != nil {
			return 0, false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		return pid, err == nil && pid > 0
	}
	var supervisor, destination int
	for {
		var haveSupervisor, haveDestination bool
		supervisor, haveSupervisor = readPID(transferPID)
		destination, haveDestination = readPID(hookPID)
		if haveSupervisor && haveDestination {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("push exited before the destination hook: %v", err)
		case <-ctx.Done():
			t.Fatal("push did not reach the destination hook")
		case <-time.After(20 * time.Millisecond):
		}
	}
	process, err := os.FindProcess(supervisor)
	if err != nil {
		t.Fatal(err)
	}
	// Keep a cleanup owner for the fixture supervisor until the push exits.
	pending := true
	defer func() {
		if pending {
			_ = process.Signal(syscall.SIGTERM)
		}
		process.Release()
	}()
	group, err := unix.Getpgid(destination)
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		pending = false
		if err == nil {
			t.Fatal("cancelled push reported success")
		}
	case <-ctx.Done():
		t.Fatal("cancelled push did not exit")
	}
	lock, err := r.state.CacheLock(ctx, MirrorCache, "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	live, inspectErr := relayGroupLive(group)
	lock.Close()
	if inspectErr != nil || live {
		t.Fatalf("destination process group still live after mirror release: %t, %v", live, inspectErr)
	}
	if r.upstreamRef(r.upstream, "refs/heads/cancelled") != "" {
		t.Fatal("cancelled push published its branch")
	}
	r.sandbox(r.state.ClonePath(), "fetch", "-q", "origin")
}
