package gitrelay

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSupportedGitVersion(t *testing.T) {
	for version, want := range map[string]bool{
		"git version 2.33.9\n":                 false,
		"git version 2.34\n":                   true,
		"git version 2.34.0\n":                 true,
		"git version 3.0.0\n":                  true,
		"git version 2.39.5 (Apple Git-154)\n": true,
		"git version 1.99.9\n":                 false,
		"unknown version":                      false,
	} {
		if got := supportedGitVersion(version); got != want {
			t.Errorf("supportedGitVersion(%q) = %t, want %t", version, got, want)
		}
	}
}

type cloneFixture struct {
	t       *testing.T
	git     string
	root    string
	project string
}

func newCloneFixture(t *testing.T) cloneFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	git, err = filepath.Abs(git)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := cloneFixture{t: t, git: git, root: root, project: filepath.Join(root, "host checkout")}
	if err := os.Mkdir(f.project, 0755); err != nil {
		t.Fatal(err)
	}
	f.run(f.project, "init", "--initial-branch=main", "--template=", "--object-format=sha1")
	f.write(f.project, "tracked", "base")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	return f
}

func (f cloneFixture) run(directory string, args ...string) string {
	f.t.Helper()
	cmd := gitCommand(context.Background(), f.git, directory, "file", args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %q: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

func (f cloneFixture) write(directory, name, contents string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(contents), 0644); err != nil {
		f.t.Fatal(err)
	}
}

func (f cloneFixture) commit(directory string) {
	f.t.Helper()
	f.run(directory, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "fixture")
}

func (f cloneFixture) checkout(directory string) Checkout {
	f.t.Helper()
	checkout, err := DetectCheckout(context.Background(), f.git, directory)
	if err != nil || checkout == nil {
		f.t.Fatalf("detect checkout: %v, %v", checkout, err)
	}
	return *checkout
}

func (f cloneFixture) expectFile(directory, name, contents string) {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, name))
	if err != nil || string(data) != contents {
		f.t.Fatalf("%s: got %q, %v; want %q", name, data, err, contents)
	}
}

func expectMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Errorf("expected %s to be absent, got %v", path, err)
	}
}

func assertIndependentObjects(t *testing.T, source, clone string) {
	t.Helper()
	assertIndependentObjectStores(t, filepath.Join(source, ".git", "objects"), filepath.Join(clone, ".git", "objects"))
}

func assertIndependentObjectStores(t *testing.T, source, destination string) {
	t.Helper()
	var original []fs.FileInfo
	for _, objects := range []string{source, destination} {
		if err := filepath.WalkDir(objects, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			if objects == source {
				original = append(original, info)
			} else {
				for _, object := range original {
					if os.SameFile(info, object) {
						t.Errorf("clone object shares a file with the host: %s", path)
					}
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	expectMissing(t, filepath.Join(destination, "info", "alternates"))
}

func TestIndependentCloneKeepsCommittedBranch(t *testing.T) {
	f := newCloneFixture(t)
	f.run(f.project, "checkout", "-b", "feature/local")
	f.write(f.project, "tracked", "unpublished commit")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	f.run(f.project, "remote", "add", "origin", filepath.Join(f.root, "unused-upstream"))
	f.write(f.project, "tracked", "unstaged modification")
	f.write(f.project, "staged", "not committed")
	f.run(f.project, "add", "staged")
	f.write(f.project, "untracked", "not committed")
	status := f.run(f.project, "status", "--porcelain")
	// Inherited Git config and repository selection must not be consulted for
	// this local preparation. This config would fail even an ordinary Git read.
	badConfig := filepath.Join(f.root, "invalid-git-config")
	if err := os.WriteFile(badConfig, []byte("[unterminated\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", badConfig)
	t.Setenv("GIT_DIR", "/nonexistent")
	checkout := f.checkout(f.project)
	if checkout.Branch != "feature/local" || checkout.Commit != f.run(f.project, "rev-parse", "HEAD") {
		t.Fatalf("wrong checkout: %#v", checkout)
	}
	clone := filepath.Join(f.root, "sandbox clone")
	if err := CreateClone(context.Background(), f.git, checkout, clone, nil); err != nil {
		t.Fatal(err)
	}
	f.expectFile(clone, "tracked", "unpublished commit")
	expectMissing(t, filepath.Join(clone, "staged"))
	expectMissing(t, filepath.Join(clone, "untracked"))
	if got := f.run(clone, "remote"); got != "" {
		t.Errorf("clone exposes the temporary host remote: %q", got)
	}
	if got := f.run(clone, "symbolic-ref", "HEAD"); got != "refs/heads/feature/local" {
		t.Errorf("clone branch = %q", got)
	}
	if got := f.run(clone, "rev-parse", "HEAD"); got != checkout.Commit {
		t.Errorf("clone tip = %q, want %q", got, checkout.Commit)
	}
	assertIndependentObjects(t, f.project, clone)
	if got := f.run(f.project, "status", "--porcelain"); got != status {
		t.Errorf("host working tree or index changed: %q, want %q", got, status)
	}
	if f.run(f.project, "remote") != "origin" || f.run(f.project, "rev-parse", "HEAD") != checkout.Commit {
		t.Error("host refs or remote changed during clone creation")
	}
	f.write(clone, "tracked", "sandbox work")
	if err := CreateClone(context.Background(), f.git, checkout, clone, nil); err == nil {
		t.Fatal("existing sandbox clone was accepted for replacement")
	}
	f.expectFile(clone, "tracked", "sandbox work")
	f.expectFile(f.project, "tracked", "unstaged modification")
}

func TestCheckoutGitVersionAdvice(t *testing.T) {
	f := newCloneFixture(t)
	const advice = "2.34 or newer; install or upgrade Git and check PATH"
	if _, err := DetectCheckout(context.Background(), "", f.project); err == nil || !strings.Contains(err.Error(), advice) || strings.Contains(err.Error(), "GIT_RELAY=off") {
		t.Fatalf("missing Git guidance: %v", err)
	}
	oldGit := filepath.Join(f.root, "old-git")
	if err := os.WriteFile(oldGit, []byte("#!/bin/sh\nprintf 'git version 2.33.9\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectCheckout(context.Background(), oldGit, f.project); err == nil || !strings.Contains(err.Error(), advice) || strings.Contains(err.Error(), "GIT_RELAY=off") {
		t.Fatalf("old Git guidance: %v", err)
	}
}

func TestCheckoutLayoutAndLinkedWorktree(t *testing.T) {
	f := newCloneFixture(t)
	plain := filepath.Join(f.root, "plain")
	if err := os.Mkdir(plain, 0755); err != nil {
		t.Fatal(err)
	}
	if checkout, err := DetectCheckout(context.Background(), "", plain); checkout != nil || err != nil {
		t.Fatalf("non-Git project requires Git: %v, %v", checkout, err)
	}
	sub := filepath.Join(f.project, "subdirectory")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := DetectCheckout(context.Background(), f.git, sub); err == nil || !strings.Contains(err.Error(), "top level") || strings.Contains(err.Error(), "GIT_RELAY=off") {
		t.Fatalf("subdirectory accepted: %v", err)
	}
	linked := filepath.Join(f.root, "linked worktree")
	f.run(f.project, "worktree", "add", "-b", "linked", linked)
	f.write(linked, "tracked", "linked branch")
	f.run(linked, "add", "tracked")
	f.commit(linked)
	checkout := f.checkout(linked)
	if checkout.Root != linked || checkout.Branch != "linked" {
		t.Fatalf("wrong linked worktree layout: %#v", checkout)
	}
	clone := filepath.Join(f.root, "linked clone")
	if err := CreateClone(context.Background(), f.git, checkout, clone, nil); err != nil {
		t.Fatal(err)
	}
	f.expectFile(clone, "tracked", "linked branch")
	f.expectFile(f.project, "tracked", "base")
}

func TestClonePreparationFailureDoesNotPublish(t *testing.T) {
	f := newCloneFixture(t)
	checkout := f.checkout(f.project)
	inside := filepath.Join(f.project, "clone")
	if err := CreateClone(context.Background(), f.git, checkout, inside, nil); err == nil {
		t.Fatal("clone destination inside the host project was accepted")
	}
	expectMissing(t, inside)
	destination := filepath.Join(f.root, "sandbox")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CreateClone(ctx, f.git, checkout, destination, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled preparation returned %v", err)
	}
	expectMissing(t, destination)
	f.write(f.project, "tracked", "branch advanced")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	if err := CreateClone(context.Background(), f.git, checkout, destination, nil); err == nil {
		t.Fatal("branch changed during preparation but was accepted")
	}
	expectMissing(t, destination)
	if temporary, err := filepath.Glob(filepath.Join(f.root, ".gitrelay-*")); err != nil || len(temporary) != 0 {
		t.Errorf("failed preparation left staging directories: %v, %v", temporary, err)
	}
}

func TestCloneWriteFailure(t *testing.T) {
	f := newCloneFixture(t)
	ctx := context.Background()
	checkout, err := DetectCheckout(ctx, f.git, f.project)
	if err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(f.root, "fake-git")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"$TEST_DIAGNOSTIC\" >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		reason string
		full   bool
	}{
		{"fatal: private-path: No space left on device", true},
		{"fatal: private-path: Permission denied", false},
		{"remote: private-path: No space left on device", false},
	} {
		t.Setenv("TEST_DIAGNOSTIC", tc.reason)
		err := CreateClone(ctx, fake, *checkout, filepath.Join(f.root, "clone"), nil)
		if err == nil {
			t.Fatal("failed clone succeeded")
		}
		message := err.Error()
		if strings.Contains(message, "private-path") || strings.Contains(message, "--clean") ||
			strings.Contains(message, "Free space on the affected filesystem") != tc.full ||
			strings.Contains(message, "preserve your work") != tc.full {
			t.Errorf("unexpected guidance: %s", message)
		}
	}
}

func TestSymbolicRefWriteAdvice(t *testing.T) {
	dir := t.TempDir()
	fake := filepath.Join(dir, "git")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho 'fatal: private-path: No space left on device' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := localGit(ctx, fake, dir, "", "symbolic-ref", "HEAD"); err == nil || strings.Contains(err.Error(), spaceAdvice) || strings.Contains(err.Error(), "private-path") {
		t.Errorf("unexpected read error: %v", err)
	}
	if _, err := writeLocalGit(ctx, fake, dir, "", "symbolic-ref", "HEAD", "refs/heads/main"); err == nil || !strings.Contains(err.Error(), spaceAdvice) || strings.Contains(err.Error(), "private-path") {
		t.Errorf("unexpected write error: %v", err)
	}
}

func TestStorageError(t *testing.T) {
	for _, cause := range []error{syscall.ENOSPC, syscall.EACCES} {
		err := storageError(&os.PathError{Op: "write", Path: "relay", Err: cause})
		if !errors.Is(err, cause) || strings.Contains(err.Error(), spaceAdvice) != (cause == syscall.ENOSPC) {
			t.Errorf("unexpected storage failure: %v", err)
		}
	}
}
