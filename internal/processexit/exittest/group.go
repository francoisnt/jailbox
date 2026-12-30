//go:build linux || darwin

// Package exittest exercises cancellation of a command with a live child.
package exittest

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// Group runs a fake command in its own directory. The child holds the
// output FIFO open until released or killed. This works for zombies too,
// which can still respond to a signal-zero probe after group shutdown.
func Group(t *testing.T, run func(context.Context, string) error) {
	for _, order := range []string{"exit first", "cancel first"} {
		t.Run(order, func(t *testing.T) {
			dir := t.TempDir()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for _, name := range []string{"release", "status"} {
				if err := unix.Mkfifo(filepath.Join(dir, name), 0600); err != nil {
					t.Fatal(err)
				}
			}
			release, err := os.OpenFile(filepath.Join(dir, "release"), os.O_RDWR|unix.O_NONBLOCK, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer release.Close()
			status, err := unix.Open(filepath.Join(dir, "status"), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer unix.Close(status)
			script := `#!/bin/sh
(printf R; read -r line && printf D) <release >status 2>/dev/null &
`
			if order == "cancel first" {
				script += "wait\n"
			} else {
				// End the session check after its first Git command.
				script += "if test \"$1\" = rev-parse; then exit 7; fi\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "git"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			done := make(chan error, 1)
			go func() { done <- run(ctx, dir) }()
			expectStatus(t, status, "R")
			if order == "cancel first" {
				cancel()
			}
			select {
			case err := <-done:
				if (order == "cancel first") != (err != nil) {
					t.Fatalf("unexpected command result: %v", err)
				}
			case <-time.After(6 * time.Second):
				t.Fatal("command did not finish")
			}
			cancel()
			// Once the caller reaps the leader, cancellation must leave a
			// surviving child alone. Earlier cancellation must kill the child.
			if _, err := release.WriteString("done\n"); err != nil {
				t.Fatal(err)
			}
			if order == "exit first" {
				expectStatus(t, status, "D")
			}
			expectStatus(t, status, "")
		})
	}
}

// Darwin does not support Go read deadlines on named pipes. Before R,
// EOF means the child has yet to open the FIFO. After R, it proves exit.
func expectStatus(t *testing.T, fd int, want string) {
	t.Helper()
	var buf [1]byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		n, err := unix.Read(fd, buf[:])
		if err == unix.EAGAIN || err == unix.EINTR || (n == 0 && err == nil && want == "R") {
			time.Sleep(time.Millisecond)
			continue
		}
		if err != nil || string(buf[:n]) != want {
			t.Fatalf("expected child response %q, got %d bytes %q, %v", want, n, buf, err)
		}
		return
	}
	t.Fatalf("timed out waiting for child response %q", want)
}
