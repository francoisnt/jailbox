package gitrelay

import (
	"crypto/sha256"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Include the working tree and all Git metadata, including lock files.
func checkoutFiles(t *testing.T, root string) map[string][32]byte {
	t.Helper()
	files := map[string][32]byte{}
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = sha256.Sum256(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestRelayCheckoutInspection(t *testing.T) {
	for _, mode := range []Mode{ModeHold, ModeDirect} {
		t.Run(string(mode), func(t *testing.T) {
			r := newRelayFixture(t, mode, true)
			ctx := t.Context()
			// Prove the programs really are active before isolating the two reads.
			record := func(name, body string) string {
				path := filepath.Join(r.root, name)
				if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch \"$0.called\"\n"+body+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
				return path
			}
			hook := record("post-commit", "exit 0")
			upload := record("upload", "exec git-upload-pack \"$@\"")
			monitor := record("monitor", "exit 1")
			r.run(r.project, "config", "core.hooksPath", r.root)
			r.run(r.project, "config", "core.fsmonitor", monitor)
			r.run(r.project, "config", "remote.origin.uploadpack", upload)
			r.run(r.project, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-qm", "inspection")
			r.run(r.project, "ls-remote", "origin")
			r.run(r.project, "config", "remote.origin.promisor", "true")
			r.relaunch(mode, true, PushAllow{})
			m, err := r.state.readManifest()
			if err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{hook, upload, monitor} {
				if err := os.Remove(path + ".called"); err != nil {
					t.Fatal("inactive control", path, err)
				}
			}
			verify := func(failure bool) {
				before := checkoutFiles(t, r.project)
				_, _, err := trustedReviewHistory(ctx, r.git, r.project, string(m.Review), nil)
				if (err != nil) != failure {
					t.Fatalf("history failure=%v: %v", failure, err)
				}
				if !maps.Equal(before, checkoutFiles(t, r.project)) {
					t.Fatal("inspection changed checkout")
				}
				for _, path := range []string{hook, upload, monitor} {
					expectMissing(t, path+".called")
				}
			}
			before := checkoutFiles(t, r.project)
			if _, err := projectSettings(ctx, r.git, r.project, "origin", os.Environ()); err != nil {
				t.Fatal(err)
			}
			if !maps.Equal(before, checkoutFiles(t, r.project)) {
				t.Fatal("settings inspection changed checkout")
			}
			verify(false)
			// A promised object is available at the remote. Local inspection must
			// fail without asking it to supply the missing commit.
			if err := os.Remove(filepath.Join(r.project, ".git", "objects", r.base[:2], r.base[2:])); err != nil {
				t.Fatal(err)
			}
			verify(true)
			if err := os.Rename(filepath.Join(r.project, ".git"), filepath.Join(r.root, "saved")); err != nil {
				t.Fatal(err)
			}
			if _, err := projectSettings(ctx, r.git, r.project, "origin", os.Environ()); err == nil {
				t.Fatal("accepted missing checkout")
			}
			if err := os.Rename(filepath.Join(r.root, "saved"), filepath.Join(r.project, ".git")); err != nil {
				t.Fatal(err)
			}
			r.write(r.project, ".git/config", "[invalid\n")
			if _, err := projectSettings(ctx, r.git, r.project, "origin", os.Environ()); err == nil {
				t.Fatal("accepted failed settings read")
			}
			verify(true)
		})
	}
}

func TestCheckoutRecoveryAdvice(t *testing.T) {
	f := newCloneFixture(t)
	checkout := f.checkout(f.project)
	checkout.Branch = ""
	err := CreateClone(t.Context(), f.git, checkout, filepath.Join(f.root, "clone"), nil)
	if err == nil || !strings.Contains(err.Error(), "check out a branch") || strings.Contains(err.Error(), "GIT_RELAY=off") {
		t.Fatal(err)
	}
	if err := os.Chmod(f.project, 0); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(f.project, 0700)
	if os.Geteuid() != 0 {
		_, err := DetectCheckout(t.Context(), f.git, f.project)
		if err == nil || !strings.Contains(err.Error(), "permissions") || strings.Contains(err.Error(), "GIT_RELAY=off") {
			t.Fatal(err)
		}
	}
}

func TestHiddenMissingPromisedObject(t *testing.T) {
	for _, rev := range []string{"HEAD", "HEAD^{tree}"} {
		t.Run(rev, func(t *testing.T) {
			f := newHiddenFixture(t)
			f.write(f.project, ".gitignore", "private\n")
			f.run(f.project, "config", "remote.origin.promisor", "true")
			f.run(f.project, "config", "remote.origin.url", "file:///nonexistent")
			id := f.run(f.project, "rev-parse", rev)
			if err := os.Remove(filepath.Join(f.project, ".git", "objects", id[:2], id[2:])); err != nil {
				t.Fatal(err)
			}
			before := checkoutFiles(t, f.project)
			if _, err := DetectCheckout(t.Context(), f.git, f.project); rev == "HEAD" && err == nil {
				t.Fatal("accepted missing HEAD")
			}
			if err := ValidateHiddenPaths(t.Context(), f.git, f.project, "", []string{"private"}); err == nil {
				t.Fatal("accepted missing object")
			}
			if !maps.Equal(before, checkoutFiles(t, f.project)) {
				t.Fatal("inspection changed checkout")
			}
		})
	}
}

func TestInspectionPeelsOnlyTrustedCommitTags(t *testing.T) {
	f := newCloneFixture(t)
	tagged := f.run(f.project, "rev-parse", "HEAD")
	f.run(f.project, "-c", "user.name=Fixture", "-c", "user.email=test@example.invalid", "tag", "-a", "release", "-m", "release")
	f.run(f.project, "tag", "file", "HEAD:tracked")
	f.write(f.project, "tracked", "second")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	review := f.run(f.project, "rev-parse", "HEAD")
	f.run(f.project, "update-ref", "refs/remotes/jailbox/pending", review)
	f.write(f.project, "tracked", "third")
	f.run(f.project, "add", "tracked")
	f.commit(f.project)
	current := f.run(f.project, "rev-parse", "HEAD")
	before := checkoutFiles(t, f.project)
	tips, _, err := trustedReviewHistory(t.Context(), f.git, f.project, "jailbox", nil)
	if err != nil || len(tips) != 2 || !slices.Contains(tips, tagged) || !slices.Contains(tips, current) || !maps.Equal(before, checkoutFiles(t, f.project)) {
		t.Fatalf("inspection returned %v, %v", tips, err)
	}
}

func TestInspectionTempOutsideAliasedCheckout(t *testing.T) {
	f := newCloneFixture(t)
	alias := filepath.Join(f.root, "alias")
	if err := os.Symlink(f.project, alias); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", f.project)
	store, err := openInspectionStore(t.Context(), f.git, alias)
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(store.dir)
	parent, err := os.Stat(filepath.Dir(store.dir))
	if err != nil {
		t.Fatal(err)
	}
	project, err := os.Stat(f.project)
	if err != nil || os.SameFile(parent, project) {
		t.Fatalf("unsafe temporary directory %q: %v", store.dir, err)
	}
}
