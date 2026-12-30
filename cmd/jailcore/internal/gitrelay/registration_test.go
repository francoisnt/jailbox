package gitrelay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolatedRegistrationConfig(t *testing.T, directory string) string {
	t.Helper()
	global := filepath.Join(directory, "user-git-config")
	if err := os.WriteFile(global, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	return global
}

func TestReviewRegistrationAndOwnedCleanup(t *testing.T) {
	emptyPodman(t)
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	ctx := context.Background()
	remote, err := IdentifyReviewRemote(ctx, f.git, f.project, "0123456789ab")
	if err != nil || remote != (ReviewRemote{"jailbox", "jailbox::0123456789ab"}) {
		t.Fatalf("review identification: %#v, %v", remote, err)
	}
	registration, err := RegisterReviewRemote(ctx, f.git, f.project, remote)
	if err != nil || !registration.Available || !registration.Created {
		t.Fatalf("new registration: %#v, %v", registration, err)
	}
	registration, err = RegisterReviewRemote(ctx, f.git, f.project, remote)
	if err != nil || !registration.Available || registration.Created {
		t.Fatalf("existing registration: %#v, %v", registration, err)
	}
	base := f.run(f.project, "rev-parse", "HEAD")
	f.run(f.project, "remote", "add", "origin", filepath.Join(f.root, "unused-origin"))
	f.run(f.project, "update-ref", "refs/remotes/jailbox/main", base)
	f.run(f.project, "update-ref", "refs/remotes/origin/main", base)
	removed, err := RemoveReviewRemote(ctx, f.git, f.project, remote)
	if err != nil || !removed {
		t.Fatalf("cleanup: %t, %v", removed, err)
	}
	if got := f.run(f.project, "remote"); got != "origin" {
		t.Errorf("remaining remotes: %q", got)
	}
	if got := f.run(f.project, "for-each-ref", "--format=%(refname)", "refs/remotes/"); got != "refs/remotes/origin/main" {
		t.Errorf("remaining tracking refs: %q", got)
	}
	if got := f.run(f.project, "rev-parse", "HEAD"); got != base {
		t.Error("cleanup changed the host branch")
	}
	if removed, err := RemoveReviewRemote(ctx, f.git, f.project, remote); err != nil || removed {
		t.Errorf("repeated cleanup: %t, %v", removed, err)
	}
}

func TestReviewRegistrationPreservesUserRemotes(t *testing.T) {
	emptyPodman(t)
	f := newCloneFixture(t)
	global := isolatedRegistrationConfig(t, f.root)
	ctx := context.Background()
	remote := ReviewRemote{"jailbox", "jailbox::0123456789ab"}
	assertCollision := func() {
		t.Helper()
		result, err := RegisterReviewRemote(ctx, f.git, f.project, remote)
		if err != nil || result.Available || result.Created {
			t.Fatalf("remote collision: %#v, %v", result, err)
		}
		if removed, err := RemoveReviewRemote(ctx, f.git, f.project, remote); err != nil || removed {
			t.Fatalf("user-owned remote removal: %t, %v", removed, err)
		}
	}
	userURL := filepath.Join(f.root, "user-owned")
	f.run(f.project, "remote", "add", "jailbox", userURL)
	assertCollision()
	if got := f.run(f.project, "remote", "get-url", "jailbox"); got != userURL {
		t.Errorf("user URL changed: %q", got)
	}
	f.run(f.project, "remote", "remove", "jailbox")
	// Effective user-level definitions also block registration. Do not alter
	// their source file simply because the local config has no matching key.
	contents := "[remote \"jailbox\"]\n\turl = " + userURL + "\n"
	if err := os.WriteFile(global, []byte(contents), 0600); err != nil {
		t.Fatal(err)
	}
	assertCollision()
	f.expectFile(f.root, filepath.Base(global), contents)
	if got := f.run(f.project, "remote"); got != "" {
		t.Errorf("global collision created a local remote: %q", got)
	}
	if err := os.WriteFile(global, nil, 0600); err != nil {
		t.Fatal(err)
	}
	f.run(f.project, "remote", "add", "jailbox/nested", userURL)
	assertCollision()
	f.run(f.project, "remote", "remove", "jailbox/nested")
	result, err := RegisterReviewRemote(ctx, f.git, f.project, remote)
	if err != nil || !result.Created {
		t.Fatalf("registration: %#v, %v", result, err)
	}
	// A modified fetch mapping must not cause cleanup to remove unrelated
	// tracking refs. Treat it as a changed registration, not owned state.
	f.run(f.project, "config", "--add", "remote.jailbox.fetch", "+refs/heads/*:refs/remotes/other/*")
	assertCollision()
	if got := f.run(f.project, "config", "--get-all", "remote.jailbox.fetch"); !strings.Contains(got, "refs/remotes/other/*") {
		t.Error("user-modified reference mapping was lost")
	}
}

func TestReviewRegistrationNamesLinkedWorktrees(t *testing.T) {
	emptyPodman(t)
	f := newCloneFixture(t)
	isolatedRegistrationConfig(t, f.root)
	ctx := context.Background()
	linked := filepath.Join(f.root, "linked worktree")
	f.run(f.project, "worktree", "add", "-b", "linked", linked)
	main, err := IdentifyReviewRemote(ctx, f.git, f.project, "0123456789ab")
	if err != nil {
		t.Fatal(err)
	}
	worktree, err := IdentifyReviewRemote(ctx, f.git, linked, "abcdef012345")
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Base(f.run(linked, "rev-parse", "--absolute-git-dir"))
	if worktree.Name != "jailbox-"+identity || main.Name == worktree.Name {
		t.Fatalf("wrong linked worktree name: %#v, want jailbox-%s", worktree, identity)
	}
	for root, remote := range map[string]ReviewRemote{f.project: main, linked: worktree} {
		result, err := RegisterReviewRemote(ctx, f.git, root, remote)
		if err != nil || !result.Created {
			t.Fatalf("worktree registration: %#v, %v", result, err)
		}
	}
	if removed, err := RemoveReviewRemote(ctx, f.git, linked, worktree); err != nil || !removed {
		t.Fatalf("linked cleanup: %t, %v", removed, err)
	}
	if got := f.run(f.project, "remote"); got != main.Name {
		t.Errorf("linked cleanup changed main registration: %q", got)
	}
}
