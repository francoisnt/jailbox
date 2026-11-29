package gitrelay

import (
	"context"
	"path/filepath"
	"testing"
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
