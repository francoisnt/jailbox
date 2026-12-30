package gitrelay

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSmallRefreshStaysPacked(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "fetch", "origin")
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	tip := r.advance(r.upstream, "main", "small change")
	r.sandbox(clone, "fetch", "origin")
	if r.run(mirror, "rev-parse", "main") != tip {
		t.Fatal("refresh missed change")
	}
	// Check the second fetch, so first-use isolation cannot mask loose objects.
	if got := r.run(mirror, "count-objects", "-v"); !strings.HasPrefix(got, "count: 0\n") || strings.Contains(got, "\npacks: 0\n") {
		t.Fatal(got)
	}
}

func TestDirectMirrorHistory(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	r.run(r.upstream, "update-ref", "-d", "refs/heads/main")
	r.sandbox(clone, "ls-remote", "origin")
	if got := r.run(mirror, "for-each-ref"); got != "" {
		t.Fatal(got)
	}
	var in strings.Builder
	for i := range 2000 {
		fmt.Fprintf(&in, "create refs/heads/topic/%d %s\n", i, r.base)
	}
	fmt.Fprintf(&in, "create refs/tags/tag %s\n", r.run(r.upstream, "rev-parse", r.base+":tracked"))
	if _, err := writeLocalGit(t.Context(), r.git, r.upstream, in.String(), "update-ref", "--stdin"); err != nil {
		t.Fatal(err)
	}
	r.run(r.upstream, "symbolic-ref", "HEAD", "refs/heads/topic/12")
	if err := os.Remove(filepath.Join(mirror, mirrorViewFile)); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "ls-remote", "origin")
	if r.run(mirror, "for-each-ref") != r.run(r.upstream, "for-each-ref") || r.run(mirror, "symbolic-ref", "HEAD") != "refs/heads/topic/12" {
		t.Fatal("lost refs")
	}
	r.run(mirror, "fsck", "--full")
	r.write(mirror, "shallow", r.base+"\n")
	if err := copyMirrorHistory(t.Context(), r.git, mirror, r.fork); err == nil || !strings.Contains(err.Error(), "complete history") {
		t.Fatal(err)
	}
}

func replaceLoose(t *testing.T, repo, id, other string) {
	t.Helper()
	path := func(id string) string { return filepath.Join(repo, "objects", id[:2], id[2:]) }
	data, err := os.ReadFile(path(other))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path(id)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path(id), data, 0400); err != nil {
		t.Fatal(err)
	}
}

func TestDamagedMirrorObjects(t *testing.T) {
	for _, suffix := range []string{":tracked", "^{tree}"} {
		t.Run(suffix, func(t *testing.T) {
			r := startReviewFixture(t, ModeHold, true)
			clone := r.state.ClonePath()
			mirror := testCachePath(t, r.state, MirrorCache, "origin")
			tip := r.advance(r.upstream, "main", "new contents")
			id := r.run(r.upstream, "rev-parse", tip+suffix)
			old := r.run(r.upstream, "rev-parse", r.base+suffix)
			// Make both objects loose, as in a mirror from an older launch.
			damage := func() {
				if err := os.RemoveAll(filepath.Join(mirror, "objects")); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(mirror, "objects"), 0700); err != nil {
					t.Fatal(err)
				}
				if _, err := writeLocalGit(t.Context(), r.git, mirror, "", "update-ref", "-d", "refs/heads/main"); err != nil {
					t.Fatal(err)
				}
				r.run(mirror, "-c", "fetch.unpackLimit=1000", "fetch", r.upstream, "main:refs/heads/main")
				replaceLoose(t, mirror, id, old)
			}
			damage()
			if out, err := r.try(clone, "fetch", "origin"); err == nil {
				t.Fatal("accepted corrupt seed", out)
			}
			expectMissing(t, filepath.Join(mirror, mirrorViewFile))
			if err := os.RemoveAll(mirror); err != nil {
				t.Fatal(err)
			}
			r.sandbox(clone, "ls-remote", "origin")
			damage()
			if out, err := r.try(clone, "fetch", "origin"); err == nil {
				t.Fatal("fetched corrupt history", out)
			}
			if gitCommand(t.Context(), r.git, mirror, "file", "push", r.fork, "main").Run() == nil || r.run(r.fork, "rev-parse", "main") != r.base {
				t.Fatal("published corrupt history")
			}
			// A separate verified copy is required for approval.
			r.run(clone, "fetch", r.upstream, "main")
			r.sandbox(clone, "reset", "--hard", tip)
			p := prepareReviewForTest(t, r, "sandbox-work")
			replaceLoose(t, r.state.retainedReviews(), id, old)
			expectReviewAgain(t, applyReviewForTest(t.Context(), r, p, io.Discard), "damaged")
		})
	}
}
