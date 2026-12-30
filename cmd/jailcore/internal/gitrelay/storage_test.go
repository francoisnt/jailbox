package gitrelay

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestIndependentBareRepositories(t *testing.T) {
	f := newCloneFixture(t)
	base := f.run(f.project, "rev-parse", "HEAD")
	f.write(f.project, "tracked", "second commit")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	checkout := f.checkout(f.project)
	f.run(f.project, "remote", "add", "origin", filepath.Join(f.root, "unused-origin"))
	f.run(f.project, "remote", "add", "team/fork", filepath.Join(f.root, "unused-fork"))
	f.run(f.project, "update-ref", "refs/remotes/origin/main", base)
	f.run(f.project, "symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	f.run(f.project, "update-ref", "refs/remotes/team/fork/topic", checkout.Commit)
	f.run(f.project, "tag", "local-tag", base)
	ctx := context.Background()
	origin := filepath.Join(f.root, "origin mirror")
	fork := filepath.Join(f.root, "fork mirror")
	incoming := filepath.Join(f.root, "incoming")
	served := filepath.Join(f.root, "served")
	for destination, remote := range map[string]string{origin: "origin", fork: "team/fork", incoming: "", served: ""} {
		if err := CreateBareRepository(ctx, f.git, checkout, destination, remote); err != nil {
			t.Fatalf("prepare repository: %v", err)
		}
		if got := f.run(destination, "rev-parse", "--is-bare-repository"); got != "true" {
			t.Errorf("not a bare repository: %q", got)
		}
		if got := f.run(destination, "remote"); got != "" {
			t.Errorf("local seed copied a remote definition: %q", got)
		}
		if got := f.run(destination, "config", "--local", "gc.autoDetach"); got != "false" {
			t.Errorf("detached auto gc setting = %q", got)
		}
		assertIndependentObjectStores(t, filepath.Join(f.project, ".git", "objects"), filepath.Join(destination, "objects"))
	}
	for repository, want := range map[string]string{
		origin:   "refs/heads/main " + base,
		fork:     "refs/heads/topic " + checkout.Commit,
		incoming: "",
		served:   "",
	} {
		if got := f.run(repository, "for-each-ref", "--format=%(refname) %(objectname)"); got != want {
			t.Errorf("seed refs = %q, want %q", got, want)
		}
	}
	assertIndependentObjectStores(t, filepath.Join(origin, "objects"), filepath.Join(fork, "objects"))
	// An empty served store must not already contain objects from any seed.
	if got := f.run(served, "cat-file", "--batch-all-objects", "--batch-check=%(objectname)"); got != "" {
		t.Errorf("unexpected served objects: %q", got)
	}
	if err := CreateBareRepository(ctx, f.git, checkout, origin, ""); err == nil {
		t.Fatal("existing repository was replaced")
	}
	if got := f.run(origin, "rev-parse", "refs/heads/main"); got != base {
		t.Error("existing mirror ref was modified")
	}
	if got := f.run(f.project, "rev-parse", "HEAD"); got != checkout.Commit {
		t.Error("host checkout changed during seed")
	}
}

func TestRelayMaintenanceKeepsRecentAndReferencedObjects(t *testing.T) {
	f := newCloneFixture(t)
	ctx := context.Background()
	repository := filepath.Join(f.root, "uploads")
	if err := CreateBareRepository(ctx, f.git, f.checkout(f.project), repository, ""); err != nil {
		t.Fatal(err)
	}
	f.run(repository, "config", "gc.autoPackLimit", "1")
	tree := f.run(f.project, "rev-parse", "HEAD^{tree}")
	now := time.Now()
	tips := make(map[string]string)
	for _, item := range []struct {
		name      string
		age       time.Duration
		reachable bool
	}{
		{"young", 24 * time.Hour, false},
		{"expired", 72 * time.Hour, false},
		{"reachable", 72 * time.Hour, true},
	} {
		tip := f.run(f.project, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
			"commit-tree", tree, "-m", item.name)
		packDir := filepath.Join(repository, "objects", "pack")
		pack := gitCommand(ctx, f.git, f.project, "", "pack-objects", "--revs", filepath.Join(packDir, "pack"))
		pack.Stdin = strings.NewReader(tip + "\n")
		output, err := pack.Output()
		if err != nil {
			t.Fatal(err)
		}
		stamp := now.Add(-item.age)
		for _, ext := range []string{".idx", ".pack"} {
			path := filepath.Join(packDir, "pack-"+strings.TrimSpace(string(output))+ext)
			if err := os.Chtimes(path, stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
		if item.reachable {
			f.run(repository, "update-ref", "refs/heads/candidate", tip)
		}
		tips[item.name] = tip
	}
	maintainCache(ctx, f.git, repository, io.Discard)
	for name, tip := range tips {
		_, err := localGit(ctx, f.git, repository, "", "cat-file", "-e", tip)
		if (err != nil) != (name == "expired") {
			t.Fatalf("maintenance retention for %s object: %v", name, err)
		}
	}
}

func TestBareRepositorySeedFailureAndAmbiguity(t *testing.T) {
	f := newCloneFixture(t)
	checkout := f.checkout(f.project)
	ctx := context.Background()
	unknown := filepath.Join(f.root, "unknown")
	if err := CreateBareRepository(ctx, f.git, checkout, unknown, "unknown"); err == nil {
		t.Fatal("unknown host remote accepted")
	}
	expectMissing(t, unknown)
	if temporary, err := filepath.Glob(filepath.Join(f.root, ".gitrelay-*")); err != nil || len(temporary) != 0 {
		t.Errorf("failed seed left staging directories: %v, %v", temporary, err)
	}
	f.run(f.project, "remote", "add", "team", filepath.Join(f.root, "unused-team"))
	// Newer Git rejects creating overlapping names with remote add.
	// Model an existing legacy configuration directly so the ambiguity
	// check remains exercised on both old and new Git versions.
	f.run(f.project, "config", "--local", "remote.team/fork.url", filepath.Join(f.root, "unused-fork"))
	f.run(f.project, "config", "--local", "--add", "remote.team/fork.fetch", "+refs/heads/*:refs/remotes/team/fork/*")
	f.run(f.project, "update-ref", "refs/remotes/team/fork/branch", checkout.Commit)
	for _, remote := range []string{"team", "team/fork"} {
		destination := filepath.Join(f.root, "mirror")
		if remote == "team/fork" {
			destination += "-fork"
		}
		if err := CreateBareRepository(ctx, f.git, checkout, destination, remote); err != nil {
			t.Fatal(err)
		}
		if refs := f.run(destination, "for-each-ref"); refs != "" {
			t.Errorf("ambiguous tracking namespace was seeded: %s", remote)
		}
	}
}

func TestConnectivityEvidence(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	ctx := t.Context()
	checkout := f.checkout(f.project)
	incoming := testCachePath(t, state, IncomingCache, "")
	if err := state.ensureCache(ctx, f.git, checkout, IncomingCache, ""); err != nil {
		t.Fatal(err)
	}
	f.run(incoming, "-c", "fetch.unpackLimit=1000", "fetch", f.project, "main:refs/heads/main")
	f.run(incoming, "symbolic-ref", "HEAD", "refs/heads/main")
	id := f.run(incoming, "rev-parse", "main^{tree}")
	tree := filepath.Join(incoming, "objects", id[:2], id[2:])
	if err := os.Chmod(tree, 0400); err != nil {
		t.Fatal(err)
	}
	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can read mode 0000")
		}
		if err := os.Chmod(tree, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.ReadFile(tree); !os.IsPermission(err) {
			t.Fatalf("expected denied read: %v", err)
		}
		if broken, err := brokenHistory(ctx, f.git, incoming); broken || err == nil {
			t.Errorf("read failure permitted replacement or use: %t %v", broken, err)
		}
		if err := os.Chmod(tree, 0400); err != nil {
			t.Fatal(err)
		}
	})
	if broken, err := brokenHistory(ctx, f.git, incoming); broken || err != nil {
		t.Fatalf("restored object: %t %v", broken, err)
	}
	if err := os.Remove(tree); err != nil {
		t.Fatal(err)
	}
	if broken, err := brokenHistory(ctx, f.git, incoming); !broken || err != nil {
		t.Fatalf("missing object: %t %v", broken, err)
	}
	// A failed fetch triggers recovery, then retries against the live clone.
	fakeSSH(t, f.root, f.git, f.project)
	m := LaunchManifest{Git: []byte(f.git), Project: []byte(f.project), Commit: checkout.Commit, Container: "fixture", SSHConfig: []byte(filepath.Join(f.root, "ssh_config"))}
	f.write(incoming, "old-cache", "broken")
	// Fail before any objects arrive. The retry must use the replacement.
	wrapper := filepath.Join(f.root, "fail-first-fetch")
	t.Setenv("TEST_NATIVE_GIT", f.git)
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
for arg do
    if [ "$arg" = fetch ] && [ -e old-cache ]; then exit 1; fi
done
exec "$TEST_NATIVE_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	m.Git = []byte(wrapper)
	if err := state.refreshReviewIncoming(ctx, m, incoming); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(incoming, "old-cache")); !os.IsNotExist(err) {
		t.Fatal("broken cache survived")
	}
	if got := f.run(incoming, "show", "main:tracked"); got != "base" {
		t.Fatal(got)
	}
}
