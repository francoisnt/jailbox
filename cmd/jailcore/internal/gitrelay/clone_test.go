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
	"time"
)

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
	// Git commit can leave maintenance running in the background. Its lock file
	// would appear as a change when a test compares the checkout's files.
	f.run(f.project, "config", "maintenance.auto", "false")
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
	if _, err := DetectCheckout(context.Background(), oldGit, f.project); err == nil || !strings.Contains(err.Error(), advice) {
		t.Fatalf("old Git guidance: %v", err)
	}
}

func TestCheckoutLayoutAndLinkedWorktree(t *testing.T) {
	f := newCloneFixture(t)
	plain := filepath.Join(f.root, "plain")
	if err := os.Mkdir(plain, 0755); err != nil {
		t.Fatal(err)
	}
	if checkout, err := DetectCheckout(context.Background(), "", plain); checkout != nil || err == nil || !strings.Contains(err.Error(), "git init") {
		t.Fatalf("non-Git project accepted or missing advice: %v, %v", checkout, err)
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

func TestUnexplainedWriteFailure(t *testing.T) {
	failed := exec.Command("false").Run()
	// Git 2.47 prints only this when symbolic-ref fills the disk.
	silent := "error: couldn't close 'HEAD.lock'\n"
	for _, tc := range []struct {
		name, output string
		free         uint64
		statErr      error
		want         error
	}{
		{"full", silent, 0, nil, errLowSpace},
		{"named", "fatal: private-path: No space left on device\n", lowSpace, nil, syscall.ENOSPC},
		{"room", silent, lowSpace, nil, nil},
		{"unknown", silent, 0, syscall.EACCES, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := explainWrite(failed, []byte(tc.output), func() (uint64, error) { return tc.free, tc.statErr })
			if !errors.Is(err, failed) {
				t.Fatalf("lost the exit status: %v", err)
			}
			for _, cause := range []error{errLowSpace, syscall.ENOSPC} {
				if errors.Is(err, cause) != (cause == tc.want) {
					t.Errorf("unexpected cause: %v", err)
				}
			}
			for _, message := range []string{writeFailure("could not write", err).Error(), storageError(err).Error()} {
				if strings.Contains(message, spaceAdvice) != (tc.want != nil) || strings.Contains(message, "private-path") {
					t.Errorf("unexpected advice: %s", message)
				}
			}
			if tc.want == errLowSpace && !strings.Contains(writeFailure("could not write", err).Error(), "may be the cause") {
				t.Error("low space reported as a certain cause")
			}
		})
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

func TestOptionalConfigFailures(t *testing.T) {
	f := newCloneFixture(t)
	f.run(f.project, "remote", "add", "origin", "unused")
	f.run(f.project, "config", "branch.main.remote", "origin")
	f.run(f.project, "config", "branch.main.merge", "refs/heads/topic")
	checkout := f.checkout(f.project)
	dst := filepath.Join(f.root, "clone")
	wrapper := filepath.Join(f.root, "git")
	t.Setenv("NATIVE_GIT", f.git)
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
for arg do
    if test "$arg" = "$FAIL_QUERY"; then
        case "$FAIL_MODE" in
            empty) exit 2 ;;
            partial) echo partial; exit 1 ;;
            diagnostic) echo diagnostic >&2; exit 1 ;;
            cancel) : > "$QUERY_STARTED"; exec sleep 10 ;;
        esac
    fi
done
exec "$NATIVE_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	mirror := filepath.Join(f.root, "mirror")
	f.run(f.root, "init", "--bare", "--template=", mirror)
	if err := configureMirror(t.Context(), f.git, mirror, "/previous"); err != nil {
		t.Fatal(err)
	}
	f.run(mirror, "config", "remote.old.url", "old")
	original, err := os.ReadFile(filepath.Join(mirror, "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"branch.main.remote", "branch.main.merge", "--get-regexp"} {
		for _, mode := range []string{"empty", "partial", "diagnostic", "cancel"} {
			t.Run(query+"/"+mode, func(t *testing.T) {
				t.Setenv("FAIL_QUERY", query)
				t.Setenv("FAIL_MODE", mode)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if mode == "cancel" {
					// Interrupt this query, after earlier preparation succeeded.
					marker := filepath.Join(t.TempDir(), "started")
					t.Setenv("QUERY_STARTED", marker)
					go func() {
						for ctx.Err() == nil {
							if _, err := os.Stat(marker); err == nil {
								cancel()
								return
							}
							time.Sleep(time.Millisecond)
						}
					}()
					defer func() {
						if ctx.Err() != context.Canceled {
							t.Error("query did not reach cancellation")
						}
					}()
				}
				if query == "--get-regexp" {
					err := configureMirror(ctx, wrapper, mirror, "/new")
					if err == nil {
						t.Fatal("accepted failed section lookup")
					}
					if !strings.Contains(err.Error(), mirror) || !strings.Contains(err.Error(), "docs/development.md#relay-cache-recovery") {
						t.Errorf("missing host recovery guidance: %v", err)
					}
					var client strings.Builder
					refuseTransfer(&client, err)
					if strings.Contains(client.String(), mirror) || !strings.Contains(client.String(), "Git relay cache unavailable") {
						t.Errorf("unexpected sandbox error: %q", client.String())
					}
					f.expectFile(mirror, "config", string(original))
				} else {
					err := CreateClone(ctx, wrapper, checkout, dst, []string{"origin"})
					if mode == "cancel" {
						if !errors.Is(err, context.Canceled) {
							t.Fatal("expected cancellation", err)
						}
					} else if err == nil || !strings.Contains(err.Error(), "branch upstream") {
						t.Fatal("expected failed tracking lookup", err)
					}
					expectMissing(t, dst)
				}
			})
		}
	}
	if err := CreateClone(t.Context(), f.git, checkout, dst, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	if f.run(dst, "config", "branch.main.remote") != "origin" || f.run(dst, "config", "branch.main.merge") != "refs/heads/topic" {
		t.Fatal("retry lost tracking")
	}
	if err := configureMirror(t.Context(), f.git, mirror, "/new"); err != nil {
		t.Fatal(err)
	}
	if f.run(mirror, "config", "include.path") != "/new/remotes" || f.run(mirror, "remote") != "" {
		t.Fatal("retry did not refresh mirror")
	}
}

func TestCloneSelectsHostHistory(t *testing.T) {
	f := newCloneFixture(t)
	host := f.project
	for range 8 {
		f.run(host, "-c", "user.name=X", "-c", "user.email=x@example.invalid", "commit", "--allow-empty", "-m", "shared")
	}
	f.run(host, "remote", "add", "origin", "unused")
	f.run(host, "remote", "add", "other", "unused")
	for _, name := range []string{"refs/heads/private", "refs/tags/release", "refs/remotes/origin/topic", "refs/remotes/other/private", "refs/notes/commits", "refs/stash"} {
		f.write(host, "tracked", name)
		f.run(host, "add", "tracked")
		f.commit(host)
		f.run(host, "update-ref", name, "HEAD")
		f.run(host, "reset", "--hard", "HEAD~")
	}
	f.run(host, "branch", "--set-upstream-to=origin/topic")
	f.run(host, "replace", "HEAD", "private")
	dst := filepath.Join(f.root, "clone")
	checkout := f.checkout(host)
	// A different source HEAD must not bring the private branch along.
	f.run(host, "symbolic-ref", "HEAD", "refs/heads/private")
	if err := CreateClone(t.Context(), f.git, checkout, dst, []string{"origin"}); err != nil {
		t.Fatal(err)
	}
	f.expectFile(dst, "tracked", "base")
	for _, ref := range []string{"private", "private:tracked", "refs/remotes/other/private", "refs/notes/commits", "refs/stash"} {
		id := f.run(host, "rev-parse", ref)
		if gitCommand(t.Context(), f.git, dst, "", "cat-file", "-e", id).Run() == nil {
			t.Fatal("unexpected object", ref)
		}
	}
	for _, ref := range []string{"refs/tags/release", "refs/remotes/origin/topic"} {
		if f.run(dst, "show", ref+":tracked") != ref {
			t.Fatal(ref)
		}
	}
	if f.run(dst, "config", "branch.main.merge") != "refs/heads/topic" || f.run(dst, "config", "branch.main.remote") != "origin" {
		t.Fatal("lost upstream")
	}
}

func TestPartialCloneAdviceOnlyAfterFailure(t *testing.T) {
	for key, value := range map[string]string{"extensions.partialClone": "somewhere", "remote.another.name.promisor": "true", "remote.disabled.promisor": "false"} {
		t.Run(key, func(t *testing.T) {
			f := newCloneFixture(t)
			checkout := f.checkout(f.project)
			f.run(f.project, "config", key, value)
			if err := CreateClone(t.Context(), f.git, checkout, filepath.Join(f.root, "success"), nil); err != nil {
				t.Fatal(err)
			}
			checkout.Branch = "missing"
			err := CreateClone(t.Context(), f.git, checkout, filepath.Join(f.root, "failure"), nil)
			if err == nil || !strings.Contains(err.Error(), "could not create independent sandbox clone") || strings.Contains(err.Error(), "partial clone. Use a full clone or download the missing contents") != (value != "false") {
				t.Fatalf("clone failure: %v", err)
			}
		})
	}
}

func TestPartialCloneMissingTrackingBranchContents(t *testing.T) {
	f := newCloneFixture(t)
	f.run(f.project, "config", "uploadpack.allowFilter", "true")
	f.run(f.project, "switch", "-c", "feature")
	f.write(f.project, "tracked", "feature only")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	f.run(f.project, "switch", "main")

	// Checkout downloads main's contents. Disconnect the local source so
	// even older Git cannot fill in the missing feature blob during import.
	host := filepath.Join(f.root, "partial")
	clone := gitCommand(t.Context(), f.git, f.root, "file", "clone", "--no-local", "--filter=blob:none", "--", f.project, host)
	clone.Env = append(clone.Env, "GIT_NO_LAZY_FETCH=0")
	if output, err := clone.CombinedOutput(); err != nil {
		t.Fatalf("partial clone: %v: %s", err, output)
	}
	f.run(host, "remote", "set-url", "origin", filepath.Join(f.root, "offline"))
	checkout := f.checkout(host)
	dst := filepath.Join(f.root, "sandbox")
	err := CreateClone(t.Context(), f.git, checkout, dst, []string{"origin"})
	if err == nil || !strings.Contains(err.Error(), "could not seed independent Git relay repository") || !strings.Contains(err.Error(), "partial clone. Use a full clone or download the missing contents") {
		t.Fatalf("tracking branch import: %v", err)
	}
	expectMissing(t, dst)
}
