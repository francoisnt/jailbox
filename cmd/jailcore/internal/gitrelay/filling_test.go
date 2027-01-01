package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLargeInitialCheck(t *testing.T) {
	for _, remote := range []bool{false, true} {
		t.Run(fmt.Sprint(remote), func(t *testing.T) {
			r := newRelayFixture(t, ModeHold, false)
			// Leave a large file in history without making every copy in the
			// fixture occupy 129 MiB. Repack only the sending clone uncompressed.
			file, err := os.CreateTemp(r.root, "large")
			if err != nil {
				t.Fatal(err)
			}
			if err := file.Truncate(129 << 20); err != nil {
				t.Fatal(err)
			}
			blob := r.run(r.project, "hash-object", "-w", file.Name())
			if err := errors.Join(file.Close(), os.Remove(file.Name())); err != nil {
				t.Fatal(err)
			}
			r.run(r.project, "update-index", "--add", "--cacheinfo", "100644,"+blob+",large")
			r.commit(r.project)
			r.run(r.project, "update-index", "--force-remove", "large")
			r.commit(r.project)
			r.run(r.project, "remote", "remove", "fork")
			if !remote {
				r.run(r.project, "remote", "remove", "origin")
			}
			if err := os.RemoveAll(r.state.root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(r.state.root, 0700); err != nil {
				t.Fatal(err)
			}
			if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, io.Discard); err != nil {
				t.Fatal(err)
			}
			r.relaunch(ModeHold, false, PushAllow{})
			clone := r.state.ClonePath()
			r.run(clone, "-c", "pack.compression=0", "repack", "-adF")
			packs, err := filepath.Glob(filepath.Join(clone, ".git/objects/pack/*.pack"))
			if err != nil || len(packs) != 1 {
				t.Fatal(err, packs)
			}
			if info, err := os.Stat(packs[0]); err != nil || info.Size() <= checkPackLimit {
				t.Fatal("small fixture", info, err)
			}
			stats := filepath.Join(r.root, "check-log")
			for range 2 {
				r.sandbox(clone, "commit", "--allow-empty", "-qm", "change")
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				haves, err := r.tryContext(ctx, clone, "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check")
				cancel()
				if err != nil || strings.TrimSpace(haves) == "" {
					t.Fatal(err, haves)
				}
				t.Setenv("RELAY_TEST_CHECK_HAVES", strings.Join(strings.Fields(haves), " "))
				r.write(r.root, "check-log", "")
				t.Setenv("RELAY_TEST_CHECK_BYTES", stats)
				r.sandbox(clone, "push", "jailbox-check", "HEAD")
				data, err := os.ReadFile(stats)
				if err != nil {
					t.Fatal(err)
				}
				var size, micros int
				if _, err := fmt.Sscanf(string(data), "git-receive-pack %d %d", &size, &micros); err != nil || size <= 0 || size > 8192 {
					t.Fatal(err, string(data))
				}
				t.Log(string(data))
			}
		})
	}
}

func TestInitialCopies(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	incoming := testCachePath(t, r.state, IncomingCache, "")
	if snapshot, err := readBranchSnapshot(incoming); err != nil || snapshot != "" {
		t.Fatal("unexpected initial snapshot", snapshot, err)
	}
	paths := []string{incoming}
	for _, name := range []string{"origin", "fork"} {
		path := testCachePath(t, r.state, MirrorCache, name)
		expectMissing(t, filepath.Join(path, mirrorViewFile))
		paths = append(paths, path)
	}
	for i, path := range paths {
		if got := r.run(path, "for-each-ref", "--format=%(refname) %(objectname)"); got != "refs/heads/main "+r.base {
			t.Fatal(path, got)
		}
		assertIndependentObjectStores(t, filepath.Join(clone, ".git/objects"), filepath.Join(path, "objects"))
		for _, other := range paths[:i] {
			assertIndependentObjectStores(t, filepath.Join(other, "objects"), filepath.Join(path, "objects"))
		}
	}
}

func TestFillRollback(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	f.run(f.project, "remote", "add", "origin", "unused")
	f.run(f.project, "update-ref", "refs/remotes/origin/main", "HEAD")
	incoming := testCachePath(t, state, IncomingCache, "")
	mirror := testCachePath(t, state, MirrorCache, "origin")
	var created FilledCopies
	prepare := func(ctx context.Context) error { return created.Prepare(ctx, state.root, f.git, f.project, io.Discard) }
	lock, err := state.CacheLock(t.Context(), ServedCache, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	err = prepare(ctx)
	cancel()
	lock.Close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if err := os.Mkdir(mirror, 0700); err != nil {
		t.Fatal(err)
	}
	f.write(mirror, mirrorViewFile, "bad")
	if err := prepare(t.Context()); err == nil {
		t.Fatal("invalid mirror accepted")
	}
	f.expectFile(mirror, mirrorViewFile, "bad")
	expectMissing(t, incoming)
	expectMissing(t, state.ClonePath())
	if err := os.Remove(filepath.Join(mirror, mirrorViewFile)); err != nil {
		t.Fatal(err)
	}
	if err := prepare(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := created.Rollback(t.Context(), state.root, io.Discard); err != nil {
		t.Fatal(err)
	}
	expectMissing(t, incoming)
	expectMissing(t, mirror)
}

// Recreate the durable states at each rename boundary. A kill before
// a rename leaves only the temporary directory for that operation.
func TestRestartAfterInterruptedFill(t *testing.T) {
	for _, prefix := range []int{0, 1, 2, 3} {
		t.Run(fmt.Sprint(prefix), func(t *testing.T) {
			r := newRelayFixture(t, ModeHold, false)
			clone := r.state.ClonePath()
			if err := os.RemoveAll(r.state.root); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(r.state.root, 0700); err != nil {
				t.Fatal(err)
			}
			r.run(r.project, "switch", "-c", "private")
			r.write(r.project, "tracked", "abandoned")
			r.run(r.project, "add", "tracked")
			r.commit(r.project)
			private := r.run(r.project, "rev-parse", "HEAD")
			var first FilledCopies
			if err := first.Prepare(t.Context(), r.state.root, r.git, r.project, io.Discard); err != nil {
				t.Fatal(err)
			}
			if len(first.paths) != 3 {
				t.Fatal(first.paths)
			}
			if err := os.Rename(clone, filepath.Join(r.state.root, ".gitrelay-interrupted")); err != nil {
				t.Fatal(err)
			}
			for _, path := range first.paths[prefix:] {
				if err := os.RemoveAll(path); err != nil {
					t.Fatal(err)
				}
			}
			r.run(r.project, "switch", "main")
			switch prefix {
			case 1:
				r.run(r.project, "remote", "remove", "origin")
				r.run(r.project, "remote", "remove", "fork")
			case 2:
				r.run(r.project, "remote", "rename", "fork", "other")
			case 3:
				r.run(r.project, "config", "remote.fork/other.url", r.fork)
			}
			var diagnostics strings.Builder
			if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, &diagnostics); err != nil {
				t.Fatal(err)
			}
			backups, err := filepath.Glob(filepath.Join(r.state.root, ".recovery-*/incoming"))
			if err != nil || len(backups) != 0 || strings.Contains(diagnostics.String(), "unpublished work") {
				t.Fatal("saved abandoned fill", backups, err, diagnostics.String())
			}
			r.relaunch(ModeHold, false, PushAllow{})
			expectMissing(t, filepath.Join(r.state.root, ".gitrelay-interrupted"))
			// Offer the exact ID without introducing the old object into the new clone.
			m, err := r.state.readActiveManifest()
			if err != nil {
				t.Fatal(err)
			}
			views, release, err := r.state.pinMirrorObjects(t.Context(), m)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			got, err := checkHaves(t.Context(), r.git, testCachePath(t, r.state, IncomingCache, ""), views, []string{private})
			if err != nil || len(got) > 0 || len(views) > 0 {
				t.Fatal(err, got, views)
			}
			for _, remote := range toStrings(m.Remotes) {
				path := testCachePath(t, r.state, MirrorCache, remote)
				if gitCommand(t.Context(), r.git, path, "", "cat-file", "-e", private).Run() == nil {
					t.Fatal("stale mirror", remote)
				}
			}
		})
	}
}

func TestMissingClonePreservesOlderIncoming(t *testing.T) {
	for _, phase := range []string{"first", "later"} {
		t.Run(phase, func(t *testing.T) {
			testMissingCloneAfterFailedRefresh(t, phase == "first")
		})
	}
}

func testMissingCloneAfterFailedRefresh(t *testing.T, first bool) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "only copy")
	p := prepareReviewForTest(t, r, "sandbox-work")
	incoming := testCachePath(t, r.state, IncomingCache, "")
	if err := os.RemoveAll(r.state.ClonePath()); err != nil {
		t.Fatal(err)
	}
	var diagnostics strings.Builder
	prepare := func() {
		if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, &diagnostics); err != nil {
			t.Fatal(err)
		}
	}
	prepare()
	if r.run(incoming, "rev-parse", "sandbox-work") != p.Candidate {
		t.Fatal("lost completed snapshot")
	}
	if first {
		// Simulate the same refs arriving before the first refresh completes.
		if err := os.Remove(filepath.Join(incoming, branchSnapshotFile)); err != nil {
			t.Fatal(err)
		}
	}
	r.write(filepath.Join(r.root, "fake-ssh-bin"), "ssh", "#!/bin/sh\nexit 1\n")
	if _, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard); err == nil || !strings.Contains(err.Error(), "could not refresh") {
		t.Fatal("expected a failed branch refresh", err)
	}
	if err := os.RemoveAll(r.state.ClonePath()); err != nil {
		t.Fatal(err)
	}
	prepare()
	backups, err := filepath.Glob(filepath.Join(r.state.root, ".recovery-*/incoming"))
	if err != nil || len(backups) != 1 || !strings.Contains(diagnostics.String(), filepath.Dir(backups[0])) ||
		r.run(backups[0], "rev-parse", "sandbox-work") != p.Candidate {
		t.Fatal(err, backups)
	}
}

func TestFilledMirrorIsolationAfterFailedFirstFetch(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	other := r.advance(r.fork, "main", "other remote")
	r.run(r.fork, "branch", "topic", "main")
	r.run(r.project, "fetch", "fork")
	r.write(r.project, "tracked", "host only")
	r.run(r.project, "add", "tracked")
	r.commit(r.project)
	host := r.run(r.project, "rev-parse", "HEAD")
	if err := os.RemoveAll(r.state.root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.state.root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeHold, false, PushAllow{})
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	fork := testCachePath(t, r.state, MirrorCache, "fork")
	for path, want := range map[string]string{
		mirror: "refs/heads/main " + r.base,
		fork:   "refs/heads/main " + other + "\nrefs/heads/topic " + other,
	} {
		if got := r.run(path, "for-each-ref", "--format=%(refname) %(objectname)"); got != want {
			t.Fatalf("%s: got %q, want %q", path, got, want)
		}
	}
	for _, id := range []string{other, host} {
		r.run(mirror, "cat-file", "-e", id)
	}
	r.run(r.upstream, "branch", "blocked", "main")
	r.write(mirror, "refs/heads/blocked.lock", "")
	clone := r.state.ClonePath()
	out, err := r.try(clone, "fetch", "origin")
	r.expectRefused(out, err, "could not fetch")
	expectMissing(t, filepath.Join(mirror, mirrorViewFile))
	if err := os.Remove(filepath.Join(mirror, "refs/heads/blocked.lock")); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeHold, false, PushAllow{})
	r.sandbox(clone, "fetch", "origin")
	for _, id := range []string{other, host} {
		if gitCommand(t.Context(), r.git, mirror, "", "cat-file", "-e", id).Run() == nil {
			t.Fatal("unrelated history survived first fetch", id)
		}
	}
}

func TestCancelFilling(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	if err := os.RemoveAll(r.state.root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.state.root, 0700); err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(r.root, "pause-fill")
	ready, release := gateScript(t, r, gate, "exit 1")
	defer release()
	t.Setenv("FILL_GATE", gate)
	t.Setenv("FILL_GIT", r.git)
	t.Setenv("FILL_ROOT", r.state.root)
	wrapper := filepath.Join(r.root, "git-wrapper")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
for arg do
    if [ "$arg" = update-ref ] && [ -d "$FILL_ROOT/incoming" ]; then exec "$FILL_GATE"; fi
done
exec "$FILL_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- PrepareSandboxClone(ctx, r.state.root, wrapper, r.project, io.Discard) }()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatal("did not reach mirror fill", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	// The incoming copy is already installed but the clone isn't.
	r.expectFile(testCachePath(t, r.state, IncomingCache, ""), initialFill, "pending\n")
	expectMissing(t, r.state.ClonePath())
	wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	lock, err := r.state.CacheLock(wait, ServedCache, "", nil)
	stop()
	if lock != nil {
		lock.Close()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Error("review admitted during fill", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(r.state.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			t.Fatal("partial fill", e.Name())
		}
	}
}
