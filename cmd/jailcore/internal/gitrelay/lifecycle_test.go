package gitrelay

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func testStateLayout(t *testing.T, root string) StateLayout {
	t.Helper()
	path := filepath.Join(root, "relay-state")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	state, err := OpenStateLayout(path)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func testCachePath(t *testing.T, state StateLayout, kind CacheKind, remote string) string {
	t.Helper()
	path, err := state.CachePath(kind, remote)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRelayStateLayout(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	paths := map[string]bool{state.ClonePath(): true}
	for _, remote := range []string{"team.git", "team.git/x", strings.Repeat("long-name", 100)} {
		path := testCachePath(t, state, MirrorCache, remote)
		if filepath.Dir(path) != state.root || paths[path] {
			t.Errorf("overlapping mirror path: %q", path)
		}
		paths[path] = true
	}
	for _, kind := range []CacheKind{IncomingCache, ServedCache} {
		path := testCachePath(t, state, kind, "")
		if paths[path] {
			t.Errorf("overlapping review path: %q", path)
		}
		paths[path] = true
	}
	if _, err := state.CachePath(CacheKind("clone"), ""); err == nil {
		t.Error("clone selected as a rebuildable cache")
	}
	testDirectory := filepath.Join(state.root, "public")
	if err := os.Mkdir(testDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(testDirectory, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStateLayout(testDirectory); err == nil {
		t.Error("non-private relay state accepted")
	}
}

func TestCacheRecoveryPreservesSandboxClone(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	checkout := f.checkout(f.project)
	ctx := context.Background()
	if err := PrepareSandboxClone(ctx, state.root, f.git, f.project, io.Discard); err != nil {
		t.Fatalf("initial clone preparation: %v", err)
	}
	f.write(state.ClonePath(), "tracked", "unpublished sandbox work")
	// After publication the sandbox owns the clone, including its Git config.
	// Reuse must not run host Git or read that config, regardless of contents.
	f.write(filepath.Join(state.ClonePath(), ".git"), "config", "[invalid\n")
	if err := PrepareSandboxClone(ctx, state.root, "/nonexistent-git", f.project, io.Discard); err != nil {
		t.Fatalf("existing clone reuse: %v", err)
	}
	f.expectFile(filepath.Join(state.ClonePath(), ".git"), "config", "[invalid\n")
	served := testCachePath(t, state, ServedCache, "")
	if err := CreateBareRepository(ctx, f.git, checkout, served, ""); err != nil {
		t.Fatal(err)
	}
	f.write(served, "checked-marker", "preserve checked state")
	incoming := testCachePath(t, state, IncomingCache, "")
	if err := state.ReplaceDamagedCache(ctx, f.git, checkout, IncomingCache, ""); err != nil {
		t.Fatal(err)
	}
	// Configuration errors alone cannot authorize replacement.
	restore := breakCacheConfig(t, incoming)
	if err := state.ensureCache(ctx, f.git, checkout, IncomingCache, ""); err == nil {
		t.Fatal("invalid configuration was accepted")
	}
	f.expectFile(incoming, "config", "[private-invalid\n")
	restore()
	if err := os.RemoveAll(filepath.Join(incoming, "objects")); err != nil {
		t.Fatal(err)
	}
	if err := state.ensureCache(ctx, f.git, checkout, IncomingCache, ""); err != nil {
		t.Fatal(err)
	}
	if err := requireBareRepository(ctx, f.git, incoming); err != nil {
		t.Fatal(err)
	}
	f.expectFile(state.ClonePath(), "tracked", "unpublished sandbox work")
	f.expectFile(served, "checked-marker", "preserve checked state")
	// A cache path replaced by a symlink must never cause recovery to follow
	// that link or delete data from the clone.
	if err := os.RemoveAll(incoming); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(state.ClonePath(), incoming); err != nil {
		t.Fatal(err)
	}
	if err := state.ReplaceDamagedCache(ctx, f.git, checkout, IncomingCache, ""); err != nil {
		t.Fatal(err)
	}
	if err := requireBareRepository(ctx, f.git, incoming); err != nil {
		t.Fatal(err)
	}
	f.expectFile(state.ClonePath(), "tracked", "unpublished sandbox work")
	f.expectFile(served, "checked-marker", "preserve checked state")
	if temporary, err := filepath.Glob(filepath.Join(state.root, ".recovery-*")); err != nil || len(temporary) != 0 {
		t.Errorf("recovery left staging directories: %v, %v", temporary, err)
	}
}

func TestFailedCacheRecoveryKeepsExistingData(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	checkout := f.checkout(f.project)
	ctx := context.Background()
	path := testCachePath(t, state, MirrorCache, "unknown")
	if err := CreateBareRepository(ctx, f.git, checkout, path, ""); err != nil {
		t.Fatal(err)
	}
	f.write(path, "marker", "existing data")
	// Preparation cannot seed an unknown remote. It must fail before moving
	// the old cache out of its location.
	if err := state.ReplaceDamagedCache(ctx, f.git, checkout, MirrorCache, "unknown"); err == nil {
		t.Fatal("unknown remote recovery succeeded")
	}
	f.expectFile(path, "marker", "existing data")
	if temporary, err := filepath.Glob(filepath.Join(state.root, ".recovery-*")); err != nil || len(temporary) != 0 {
		t.Errorf("failed recovery left staging directories: %v, %v", temporary, err)
	}
}

func TestRelayCacheLocks(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	ctx := context.Background()
	first, err := state.CacheLock(ctx, IncomingCache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close() })
	flags, err := unix.FcntlInt(first.Fd(), unix.F_GETFD, 0)
	if err != nil || flags&unix.FD_CLOEXEC == 0 {
		t.Fatalf("lock descriptor is inheritable: %d, %v", flags, err)
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if other, err := state.CacheLock(short, ServedCache, "", nil); !errors.Is(err, context.DeadlineExceeded) {
		if other != nil {
			other.Close()
		}
		t.Fatalf("served did not wait for incoming: %v", err)
	}
	for _, remote := range []string{"origin", "team/fork"} {
		lock, err := state.CacheLock(ctx, MirrorCache, remote, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lock.Close() })
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	served, err := state.CacheLock(ctx, ServedCache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	served.Close()
	// The review lock must not follow a substituted path.
	lockPath := testCachePath(t, state, MirrorCache, "invalid") + ".lock"
	if err := os.Symlink(filepath.Join(state.root, "review.lock"), lockPath); err != nil {
		t.Fatal(err)
	}
	if lock, err := state.CacheLock(ctx, MirrorCache, "invalid", nil); err == nil {
		lock.Close()
		t.Fatal("symlink lock accepted")
	}
}

// An operation must not release its cache lock while cancellation leaves
// a Git subprocess alive. Use a disposable process group (no real remote).
func TestRelayCancellationDrainsProcessGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	state := testStateLayout(t, t.TempDir())
	lock, err := state.CacheLock(ctx, MirrorCache, "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := newRelayCommand(superviseTransfers(ctx, lock), "/bin/sh", "-c",
		"sleep 60 & printf '%s\\n' \"$$\" > \"$1\"; wait", "fixture", ready)
	done := make(chan error, 1)
	go func() {
		err := cmd.Run()
		lock.Close()
		done <- err
	}()
	var pgid int
	deadline := time.Now().Add(5 * time.Second)
	for {
		if data, err := os.ReadFile(ready); err == nil {
			pgid, err = strconv.Atoi(strings.TrimSpace(string(data)))
			if err == nil {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("process group did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not drain Git's process group")
	}
	next, err := state.CacheLock(context.Background(), MirrorCache, "origin", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if live, err := relayGroupLive(pgid); err != nil || live {
		t.Fatalf("live subprocess after releasing lock: %t, %v", live, err)
	}
}

func TestRelayAdmissionOutlivesForwardingWorker(t *testing.T) {
	state := testStateLayout(t, t.TempDir())
	worker, err := BeginTransfer(context.Background(), state.root)
	if err != nil {
		t.Fatal(err)
	}
	// Inherited ExtraFiles share the same open file description as Dup.
	fd, err := unix.Dup(int(worker.Fd()))
	if err != nil {
		worker.Close()
		t.Fatal(err)
	}
	supervisor := os.NewFile(uintptr(fd), "supervisor")
	defer supervisor.Close()
	worker.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if lock, err := state.quiesce(ctx, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		if lock != nil {
			lock.Close()
		}
		t.Fatalf("retirement bypassed active supervisor: %v", err)
	}
	supervisor.Close()
	lock, err := state.quiesce(context.Background(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
}

func TestRetainedCloneSkipsGitOnlyDuringClonePreparation(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	git := filepath.Join(f.root, "old-git")
	marker := git + ".called"
	if err := os.WriteFile(git, []byte("#!/bin/sh\n: > \"$0.called\"\necho git version 2.33.9\n"), 0700); err != nil {
		t.Fatal(err)
	}
	prepare := func() error { return PrepareSandboxClone(t.Context(), state.root, git, f.project, io.Discard) }
	f.write(state.root, "clone", "")
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("file: %v", err)
	}
	if err := os.Remove(state.ClonePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.project, state.ClonePath()); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "real directory") {
		t.Fatalf("link: %v", err)
	}
	if err := os.Remove(state.ClonePath()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(state.ClonePath(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	expectMissing(t, marker)

	f.run(f.project, "symbolic-ref", "HEAD", "refs/heads/unborn")
	for binary, want := range map[string]string{"": gitVersionAdvice, git: gitVersionAdvice, f.git: "cannot read the host HEAD commit"} {
		if _, _, err := PrepareLaunch(t.Context(), state.root, binary, f.project, LaunchSettings{}, io.Discard); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("launch with %q: %v", binary, err)
		}
	}
	f.expectFile(f.root, "old-git.called", "")
}

func TestLaunchCleansAbandonedRelayCopies(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	root := r.state.root
	launch := func(ctx context.Context, diagnostics io.Writer) error {
		self, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		settings := LaunchSettings{Mode: ModeHold, ProjectID: relayTestProjectID, Container: "fixture", SSHConfig: r.sshConfig, ServerDir: r.server, Core: self}
		_, _, err = PrepareLaunch(ctx, root, r.git, r.project, settings, diagnostics)
		return err
	}
	remove := []string{".gitrelay-123", ".mirror-view-456"}
	keep := []string{".recovery-123", ".mirror-view-old/seed", ".gitrelay", ".mirror-view", ".worktree-other", "clone"}
	for _, name := range append(remove, keep...) {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
		r.write(path, "data", "keep")
	}
	if err := os.Symlink(r.state.ClonePath(), filepath.Join(root, ".gitrelay-link")); err != nil {
		t.Fatal(err)
	}
	r.write(root, ".mirror-view-file", "keep")
	for _, acquire := range []func() (*os.File, error){
		func() (*os.File, error) { return BeginTransfer(t.Context(), root) },
		func() (*os.File, error) { return r.state.CacheLock(t.Context(), ServedCache, "", nil) },
	} {
		lock, err := acquire()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		err = launch(ctx, io.Discard)
		cancel()
		lock.Close()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("launch did not wait", err)
		}
		for _, dir := range remove {
			r.expectFile(filepath.Join(root, dir), "data", "keep")
		}
	}
	r.write(filepath.Dir(r.sshConfig), "key.pub", "new generation")
	var diagnostics strings.Builder
	if err := launch(t.Context(), &diagnostics); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostics.String(), ".mirror-view-old/seed") {
		t.Fatal("missing retained copy warning", diagnostics.String())
	}
	for _, dir := range remove {
		expectMissing(t, filepath.Join(root, dir))
	}
	for _, dir := range append(keep, ".gitrelay-link") {
		r.expectFile(filepath.Join(root, dir), "data", "keep")
	}
	r.expectFile(root, ".mirror-view-file", "keep")
}

func TestAbandonedCopyInspectionFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory search permissions")
	}
	state := testStateLayout(t, t.TempDir())
	dir := filepath.Join(state.root, ".mirror-view-123")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0400); err != nil {
		t.Fatal(err)
	}
	err := state.removeAbandonedCopies(io.Discard)
	if !errors.Is(err, os.ErrPermission) {
		t.Errorf("expected failed seed inspection: %v", err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
}
