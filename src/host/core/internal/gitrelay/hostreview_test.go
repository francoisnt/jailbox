package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func startReviewFixture(t *testing.T, mode Mode, remotes bool) relayFixture {
	t.Helper()
	r := newRelayFixture(t, mode, false)
	if !remotes {
		r.run(r.project, "remote", "remove", "origin")
		r.run(r.project, "remote", "remove", "fork")
		r.relaunch(mode, false, PushAllow{})
	}
	r.hostRefs = r.run(r.project, "for-each-ref", "--format=%(refname) %(objectname)")
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeSSH(t, r.root, r.git, r.state.ClonePath())
	r.sandbox(r.state.ClonePath(), "switch", "-qc", "sandbox-work")
	return r
}

func (r relayFixture) reviewProject() reviewProject {
	return reviewProject{relayDir: r.state.root, root: r.project}
}

func prepareReviewForTest(t *testing.T, r relayFixture, branch string) reviewprotocol.Prepared {
	t.Helper()
	p, err := r.reviewProject().prepare(context.Background(), branch, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func applyReviewForTest(ctx context.Context, r relayFixture, p reviewprotocol.Prepared, diagnostics io.Writer) error {
	return r.reviewProject().apply(ctx, string(p.Branch), p.Candidate, p.Expected, p.Token, diagnostics)
}

func expectReviewRefusal(t *testing.T, err error, result, cause string) {
	t.Helper()
	var refused reviewRefusal
	if !errors.As(err, &refused) || refused.result != result || !strings.Contains(refused.message, cause) {
		t.Fatalf("wanted %s containing %q, got %#v", result, cause, err)
	}
}

func TestHostReviewKeepsExactCandidateAndWorktree(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "jailbox.conf", "temporary launch change\n")
	r.sandbox(clone, "add", ".")
	r.sandbox(clone, "commit", "-qm", "launch change")
	first := r.sandbox(clone, "rev-parse", "HEAD")
	r.sandbox(clone, "rm", "-q", "jailbox.conf")
	r.write(clone, "incoming", "approved contents\n")
	r.write(clone, "hook-body", "#!/bin/sh\ncat incoming > hook-ran\n")
	r.sandbox(clone, "add", ".")
	r.sandbox(clone, "update-index", "--chmod=+x", "hook-body")
	r.sandbox(clone, "commit", "-qm", "ordinary and reverted changes")
	candidate := r.sandbox(clone, "rev-parse", "HEAD")
	r.write(clone, "tracked", "unstaged sandbox edit\n")
	r.write(clone, "staged", "staged sandbox edit\n")
	r.sandbox(clone, "add", "staged")
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	m.Anchors = [][]byte{[]byte("jailbox.conf")}
	if err := r.state.writeManifest(m); err != nil {
		t.Fatal(err)
	}

	// The host hook dispatches to a script that exists only in the candidate.
	// Preparing and the subsequent refusals must never run it.
	hook := filepath.Join(r.project, ".git", "hooks", "post-merge")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexec ./hook-body\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	status := r.sandbox(clone, "status", "--porcelain")
	p := prepareReviewForTest(t, r, "main")
	newBranch := prepareReviewForTest(t, r, "approved")
	if string(p.Checkout) != r.project || len(newBranch.Checkout) != 0 {
		t.Fatalf("wrong prepared checkout paths: main %q, approved %q", p.Checkout, newBranch.Checkout)
	}
	if p.Expected != r.base || p.Candidate != candidate || string(p.SandboxBranch) != "sandbox-work" ||
		len(p.Commits) != 2 || p.Commits[0].ID != first || !p.LaunchInputs ||
		!p.Commits[0].Changes[0].Review || !p.Commits[1].Changes[2].Review {
		t.Fatalf("wrong checked review: %+v", p)
	}
	if want := []reviewprotocol.File{{Path: []byte("hook-body"), Status: "A"}, {Path: []byte("incoming"), Status: "A"}}; !reflect.DeepEqual(p.Files, want) {
		t.Fatalf("wrong approval summary: %+v", p.Files)
	}
	if newBranch.Expected != "" || len(newBranch.Files) != 3 || string(newBranch.Files[2].Path) != "jailbox.conf" {
		t.Fatalf("wrong new-branch summary: %+v", newBranch)
	}
	r.expectHostUnchanged()
	if r.sandbox(clone, "status", "--porcelain") != status || r.run(r.project, "status", "--porcelain") != "" {
		t.Fatal("preparation changed a checkout or index")
	}
	if _, err := os.Stat(filepath.Join(r.project, "hook-ran")); !os.IsNotExist(err) {
		t.Fatal("preparation ran the host hook")
	}

	ctx := context.Background()
	r.write(r.project, "tracked", "host edit")
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.FixCheckout, "unstaged")
	r.run(r.project, "restore", "tracked")
	for _, ignored := range []bool{false, true} {
		if ignored {
			if err := os.MkdirAll(filepath.Join(r.project, ".git", "info"), 0700); err != nil {
				t.Fatal(err)
			}
			r.write(r.project, ".git/info/exclude", "/incoming\n")
		}
		r.write(r.project, "incoming", "unapproved host file\n")
		expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.FixCheckout, "incoming")
		data, err := os.ReadFile(filepath.Join(r.project, "incoming"))
		if err != nil || string(data) != "unapproved host file\n" {
			t.Fatalf("host file changed: %s, %v", data, err)
		}
		if err := os.Remove(filepath.Join(r.project, "incoming")); err != nil {
			t.Fatal(err)
		}
	}
	// Move the sandbox tip and replace its served snapshot. A retained review
	// must survive both that and the absence of running sandbox SSH.
	r.sandbox(clone, "reset", "-q", "--hard", r.base)
	_ = prepareReviewForTest(t, r, "other")
	var diagnostics strings.Builder
	if err := applyReviewForTest(ctx, r, newBranch, &diagnostics); err != nil ||
		!strings.Contains(diagnostics.String(), "sandbox branch changed") {
		t.Fatalf("apply after moving sandbox ref: %v, %s", err, diagnostics.String())
	}
	if r.run(r.project, "rev-parse", "approved") != candidate || r.run(r.project, "rev-parse", "HEAD") != r.base {
		t.Fatal("approval did not update exactly its target")
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatal(err)
	}
	when, err := os.ReadFile(filepath.Join(r.project, "hook-ran"))
	if err != nil || string(when) != "approved contents\n" || r.run(r.project, "rev-parse", "HEAD") != candidate {
		t.Fatalf("fast-forward did not run the approved hook against approved files: %v, %s", err, when)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "moved")
}

func TestHostReviewTrustAndOfflineRefresh(t *testing.T) {
	r := startReviewFixture(t, ModeDirect, true)
	clone := r.state.ClonePath()
	upstream := r.advance(r.upstream, "main", "trusted upstream")
	r.run(clone, "fetch", r.upstream, "main")
	r.sandbox(clone, "reset", "-q", "--hard", upstream)
	r.write(clone, "introduced", "not published")
	r.sandbox(clone, "add", "introduced")
	r.sandbox(clone, "commit", "-qm", "sandbox")
	p := prepareReviewForTest(t, r, "approved")
	if len(p.Commits) != 1 || p.Commits[0].Parent != upstream {
		t.Fatalf("review did not refresh upstream or excluded wrong history: %+v", p)
	}
	if err := os.Rename(r.upstream, r.upstream+".offline"); err != nil {
		t.Fatal(err)
	}
	var diagnostics strings.Builder
	offline, err := r.reviewProject().prepare(context.Background(), "offline", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "using its last relay copy") || !reflect.DeepEqual(offline.Commits, p.Commits) {
		t.Fatalf("offline review: %v, %s, %+v", err, diagnostics.String(), offline)
	}
	if err := os.Rename(r.upstream+".offline", r.upstream); err != nil {
		t.Fatal(err)
	}
	// Remove the upstream-only base without trusting it via any host ref.
	r.run(r.upstream, "update-ref", "refs/heads/main", r.base, upstream)
	_ = prepareReviewForTest(t, r, "recheck")
	expectReviewRefusal(t, applyReviewForTest(context.Background(), r, p, io.Discard), reviewprotocol.ReviewAgain, "no longer in trusted history")
	// A real direct push updates the remote. Later review does not show
	// already published commits as new, and the earlier token still works.
	r.sandbox(clone, "push", "origin", "HEAD:refs/heads/work")
	known := prepareReviewForTest(t, r, "trusted")
	if known.Candidate != p.Candidate || len(known.Commits) != 0 {
		t.Fatalf("already published history reported as new: %+v", known)
	}
	for _, approved := range []reviewprotocol.Prepared{p, known} {
		if err := applyReviewForTest(context.Background(), r, approved, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if r.upstreamRef(r.upstream, "refs/heads/approved") != "" || r.upstreamRef(r.upstream, "refs/heads/trusted") != "" {
		t.Fatal("review pushed to the remote")
	}
}

func TestHostReviewLinkedCheckoutAndConcurrency(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "new content")
	r.sandbox(clone, "commit", "-qam", "new")
	worktree := filepath.Join(r.root, "work tree")
	r.run(r.project, "worktree", "add", "-qb", "destination", worktree)
	results := make(chan reviewprotocol.Prepared, 2)
	failed := make(chan error, 2)
	for range 2 {
		go func() {
			result, err := r.reviewProject().prepare(context.Background(), "destination", io.Discard)
			results <- result
			failed <- err
		}()
	}
	first, second := <-results, <-results
	for range 2 {
		if err := <-failed; err != nil {
			t.Fatal(err)
		}
	}
	if first.Candidate != second.Candidate || first.Token == second.Token {
		t.Fatal("concurrent prepares did not produce independent tokens for the same candidate")
	}
	if string(first.Checkout) != worktree || string(second.Checkout) != worktree {
		t.Fatalf("wrong prepared linked checkout: %q and %q, want %q", first.Checkout, second.Checkout, worktree)
	}

	moved := filepath.Join(r.root, "moved work tree")
	r.run(r.project, "worktree", "move", worktree, moved)
	worktree = moved
	r.write(worktree, "tracked", "dirty")
	expectReviewRefusal(t, applyReviewForTest(context.Background(), r, first, io.Discard), reviewprotocol.FixCheckout, "moved work tree")
	r.run(worktree, "restore", "tracked")
	for _, p := range []reviewprotocol.Prepared{first, second} {
		go func() { failed <- applyReviewForTest(context.Background(), r, p, io.Discard) }()
	}
	a, b := <-failed, <-failed
	if a != nil {
		a, b = b, a
	}
	if a != nil {
		t.Fatalf("no apply succeeded: %v / %v", a, b)
	}
	expectReviewRefusal(t, b, reviewprotocol.ReviewAgain, "moved")
	if r.run(worktree, "rev-parse", "HEAD") != first.Candidate ||
		r.run(r.project, "rev-parse", "HEAD") != r.base || r.run(worktree, "status", "--porcelain") != "" {
		t.Fatal("wrong worktree was updated")
	}

	r.sandbox(r.project, "commit", "--allow-empty", "-qm", "different descendant")
	diverged := prepareReviewForTest(t, r, "main")
	expectReviewRefusal(t, applyReviewForTest(context.Background(), r, diverged, io.Discard), reviewprotocol.MergeByHand, "does not fast-forward")
}

func TestHostReviewRetentionExpiryAndDamage(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "review candidate")
	p := prepareReviewForTest(t, r, "destination")
	ctx := context.Background()
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	repo := r.state.retainedReviews()
	preparedAt := time.Now().Add(-reviewLifetime)
	old, err := saveReview(ctx, r.git, repo, p, []string{r.base}, preparedAt)
	if err != nil {
		t.Fatal(err)
	}
	p.Token = old
	if err := r.state.pruneReviews(ctx, m, preparedAt.Add(reviewLifetime), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := loadReview(ctx, r.git, repo, string(p.Branch), p.Candidate, p.Expected, old); err != nil {
		t.Fatalf("exactly seven days should still be retained: %v", err)
	}
	if err := r.state.pruneReviews(ctx, m, preparedAt.Add(reviewLifetime+time.Nanosecond), io.Discard); err != nil {
		t.Fatal(err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "unavailable")

	p = prepareReviewForTest(t, r, "destination")
	_, tag, _ := parseReviewToken(p.Token, len(p.Candidate))
	if err := os.Remove(filepath.Join(repo, "objects", tag[:2], tag[2:])); err != nil {
		t.Fatal(err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "damaged")
	recovered := prepareReviewForTest(t, r, "destination")
	if err := applyReviewForTest(ctx, r, recovered, io.Discard); err != nil {
		t.Fatalf("fresh review after damaged candidate record: %v", err)
	}
}

func TestHostReviewRenderingUsesSelectedMergeComparison(t *testing.T) {
	f := newHistoryFixture(t)
	base := f.commit(map[string]string{"locked": "old", "policy": "old"})
	left := f.commit(map[string]string{"locked": "old", "policy": "left"}, base)
	right := f.commit(map[string]string{"locked": "new", "policy": "old"}, base)
	candidate := f.commit(map[string]string{"locked": "new", "policy": "left", "source": "new"}, left, right)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"locked"}, Review: []string{"policy"}}
	ctx := context.Background()
	result, err := CheckHistory(ctx, f.git, f.repo, candidate, []string{left, right}, policy, ReviewFetch)
	if err != nil {
		t.Fatal(err)
	}
	p := reviewprotocol.Prepared{Candidate: candidate, Expected: left}
	if err := describeReview(ctx, f.git, f.repo, policy, result, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Commits) != 1 || p.Commits[0].Parent != right || len(p.Commits[0].Changes) != 2 {
		t.Fatalf("wrong selected comparison: %+v", p.Commits)
	}
	changes := p.Commits[0].Changes
	if !changes[0].Review || !bytes.Equal(changes[0].Path, []byte("policy")) ||
		!bytes.Equal(p.Blobs[changes[0].Before.ID], []byte("old")) || !bytes.Equal(p.Blobs[changes[0].After.ID], []byte("left")) ||
		changes[1].Review || !bytes.Equal(changes[1].Path, []byte("source")) {
		t.Fatalf("review and full views diverged from selected parent: %+v", changes)
	}
	if len(p.Files) != 2 || string(p.Files[0].Path) != "locked" {
		t.Fatalf("approval summary omitted trusted changes: %+v", p.Files)
	}
}

func TestHostReviewStoppedDetachedAndProtected(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	ctx := context.Background()
	refused := func(cause string) {
		t.Helper()
		_, err := r.reviewProject().prepare(ctx, "main", io.Discard)
		if err == nil || !strings.Contains(err.Error(), cause) {
			t.Fatalf("expected %q: %v", cause, err)
		}
	}
	r.sandbox(clone, "checkout", "-q", "--detach")
	refused("detached HEAD")
	r.sandbox(clone, "switch", "-q", "sandbox-work")
	r.write(clone, "protected", "unapproved")
	r.sandbox(clone, "commit", "-qam", "locked")
	refused("read-only")
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	refused("stopped")
}

func TestHostReviewExpectedRefIsEnforcedByGit(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.run(r.project, "branch", "target", r.base)
	r.sandbox(r.project, "commit", "--allow-empty", "-qm", "different host commit")
	moved := r.run(r.project, "rev-parse", "HEAD")
	clone := r.state.ClonePath()
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "approved sandbox commit")
	p := prepareReviewForTest(t, r, "target")
	// Move target just as Git starts the expected-old-value transaction.
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(r.root, "git")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1 $2 $3" = '--no-replace-objects update-ref --no-deref' ]; then
  '%s' update-ref refs/heads/target %s || exit 1
fi
exec '%s' "$@"
`, r.git, moved, r.git)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	m.Git = []byte(wrapper)
	if err := r.state.writeManifest(m); err != nil {
		t.Fatal(err)
	}
	expectReviewRefusal(t, applyReviewForTest(context.Background(), r, p, io.Discard), reviewprotocol.ReviewAgain, "moved")
	if got := r.run(r.project, "rev-parse", "target"); got != moved {
		t.Fatalf("concurrent host update was overwritten: %s", got)
	}
}

func TestHostReviewApplyOverridesMergeMode(t *testing.T) {
	for _, tc := range []struct {
		name, key, value string
	}{
		{"squash", "branch.topic=review.mergeOptions", "--squash"},
		{"strategy", "pull.twohead", "ours"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := startReviewFixture(t, ModeHold, false)
			r.run(r.project, "switch", "-qc", "topic=review")
			r.run(r.project, "config", tc.key, tc.value)
			clone := r.state.ClonePath()
			r.write(clone, "tracked", "reviewed contents")
			r.sandbox(clone, "commit", "-qam", "candidate")
			p := prepareReviewForTest(t, r, "topic=review")
			if err := applyReviewForTest(t.Context(), r, p, io.Discard); err != nil {
				t.Fatal(err)
			}
			if head := r.run(r.project, "rev-parse", "HEAD"); head != p.Candidate {
				t.Fatalf("applied %s, want %s", head, p.Candidate)
			}
			if status := r.run(r.project, "status", "--porcelain"); status != "" {
				t.Fatalf("approval left a dirty checkout: %s", status)
			}
		})
	}
}

func TestHostReviewApplyVerifiesMergedRef(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")

	// Git still reports a successful merge if its post-merge hook moves
	// the branch back to the original commit.
	hook := filepath.Join(r.project, ".git", "hooks", "post-merge")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\nexec git update-ref refs/heads/main " + p.Expected + "\n"
	if err := os.WriteFile(hook, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(hook, 0700); err != nil {
		t.Fatal(err)
	}
	err := applyReviewForTest(t.Context(), r, p, io.Discard)
	var refusal reviewRefusal
	if err == nil || !strings.Contains(err.Error(), "host branch \"main\" did not advance to "+p.Candidate) || errors.As(err, &refusal) {
		t.Fatalf("expected a plain failure after the merge hook changed the ref: %v", err)
	}
	r.expectHostUnchanged()
}

func TestHostReviewInterruptedRefreshPreservesCompletedCopy(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	base := prepareReviewForTest(t, r, "baseline")
	mirror, err := r.state.CachePath(MirrorCache, "origin")
	if err != nil {
		t.Fatal(err)
	}
	old, err := readMirrorView(mirror)
	if err != nil || old == nil {
		t.Fatalf("missing completed view: %v", err)
	}
	_ = r.advance(r.upstream, "main", "upstream change")
	// Pause Git inside the upstream upload-pack. Cancellation must release
	// the mirror lock without publishing a partial refresh.
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	m.ProjectConfig = true
	if err := r.state.writeManifest(m); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(r.root, "gate-upload-pack")
	ready, release := gateScript(t, r, script, "exec git-upload-pack \"$@\"")
	defer release()
	r.run(r.project, "config", "remote.origin.uploadpack", script)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	opCtx, interrupt := context.WithCancel(ctx)
	defer interrupt()
	done := make(chan error, 1)
	go func() {
		_, err := r.reviewProject().prepare(opCtx, "interrupted", io.Discard)
		done <- err
	}()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("refresh ended before the interruption: %v", err)
		case <-ctx.Done():
			t.Fatal("refresh never entered upload-pack")
		case <-time.After(20 * time.Millisecond):
		}
	}
	blocked, stopWaiting := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stopWaiting()
	if err := Quiesce(blocked, r.state.root, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("quiesce did not wait for the review's mirror refresh: %v", err)
	}
	interrupt()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("wanted refresh cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("interrupted refresh did not finish")
	}
	after, err := readMirrorView(mirror)
	if err != nil || !reflect.DeepEqual(old, after) {
		t.Fatalf("interrupted refresh changed completed view: %+v, %v", after, err)
	}
	release()
	next := prepareReviewForTest(t, r, "next")
	if base.Candidate != next.Candidate {
		t.Fatal("interruption changed the sandbox branch")
	}
}

func TestHostReviewRetainedObjectsSurviveReviewCacheRecovery(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "candidate to retain")
	r.sandbox(clone, "commit", "-qam", "candidate")
	p := prepareReviewForTest(t, r, "destination")
	r.sandbox(clone, "reset", "-q", "--hard", r.base)
	ctx := context.Background()
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range []CacheKind{IncomingCache, ServedCache} {
		if err := r.state.ReplaceDamagedCache(ctx, r.git, m.checkout(), kind, ""); err != nil {
			t.Fatal(err)
		}
	}
	serve := prepareReviewForTest(t, r, "another")
	if serve.Candidate != r.base {
		t.Fatal("later preparation did not replace the served snapshot")
	}
	served, _ := r.state.CachePath(ServedCache, "")
	hold := r.state.retainedReviews()
	r.run(hold, "gc", "--prune=now")
	if refs, err := branchTips(ctx, r.git, served); err != nil || len(refs) == 0 {
		t.Fatalf("served state contains non-branch retention refs: %+v %v", refs, err)
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatalf("cache recovery lost retained candidate: %v", err)
	}
}

func TestHostReviewBatchesAndPrioritizesRequiredContents(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	large := strings.Repeat("x", reviewBlobLimit)
	base := f.commit(map[string]string{"required": "base"})
	candidate := f.commit(map[string]string{"required": "protected", "asset": large, "ordinary": "small"}, base)
	policy := pathpolicy.PathPolicy{RootWritable: true, Review: []string{"required"}}
	checked, err := CheckHistory(ctx, f.git, f.repo, candidate, []string{base}, policy, ReviewFetch)
	if err != nil {
		t.Fatal(err)
	}
	p := reviewprotocol.Prepared{Candidate: candidate, Expected: base}
	if err := describeReview(ctx, f.git, f.repo, policy, checked, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != 3 || len(p.Commits) != 1 || len(p.Commits[0].Changes) != 3 {
		t.Fatalf("ordinary omissions lost change metadata: %+v", p.Files)
	}
	for _, change := range p.Commits[0].Changes {
		switch path := string(change.Path); path {
		case "asset":
			if size := p.OmittedBlobs[change.After.ID]; size != int64(len(large)) {
				t.Fatalf("omitted asset size = %d", size)
			}
		case "required":
			if !change.Review || string(p.Blobs[change.Before.ID]) != "base" || string(p.Blobs[change.After.ID]) != "protected" {
				t.Fatal("an oversized ordinary asset starved required content")
			}
		case "ordinary":
			if string(p.Blobs[change.After.ID]) != "small" {
				t.Fatal("small ordinary content was skipped")
			}
		}
	}

	policy.Review = append(policy.Review, "asset")
	checked, err = CheckHistory(ctx, f.git, f.repo, candidate, []string{base}, policy, ReviewFetch)
	if err != nil {
		t.Fatal(err)
	}
	if err := describeReview(ctx, f.git, f.repo, policy, checked, &p); err == nil ||
		!strings.Contains(err.Error(), "review-required contents exceed") {
		t.Fatalf("review-required overflow had no explicit refusal: %v", err)
	}
}

func TestHostReviewBatchesMoreThan4096Blobs(t *testing.T) {
	f := newHistoryFixture(t)
	var paths strings.Builder
	const count = 4100
	for i := range count {
		path := filepath.Join(filepath.Dir(f.repo), fmt.Sprintf("blob-%d", i))
		if err := os.WriteFile(path, []byte(fmt.Sprint(i)), 0600); err != nil {
			t.Fatal(err)
		}
		paths.WriteString(path + "\n")
	}
	var p reviewprotocol.Prepared
	for i, id := range strings.Fields(f.run(paths.String(), "hash-object", "--stdin-paths", "--no-filters", "-w")) {
		if i == 0 {
			p.Commits = []reviewprotocol.Commit{{}}
		}
		p.Commits[0].Changes = append(p.Commits[0].Changes, reviewprotocol.Change{
			Before: reviewprotocol.Object{Mode: "000000"},
			After:  reviewprotocol.Object{Mode: "100644", ID: id},
		})
	}
	if err := readReviewBlobs(context.Background(), f.git, f.repo, &p); err != nil {
		t.Fatal(err)
	}
	if len(p.Blobs) != count || len(p.OmittedBlobs) != 0 {
		t.Fatalf("batched %d blobs, with %d omitted, want %d included", len(p.Blobs), len(p.OmittedBlobs), count)
	}
}

func TestHostReviewRecoversDamagedRetentionStorage(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	p := prepareReviewForTest(t, r, "first")
	if err := os.Remove(filepath.Join(r.state.retainedReviews(), "HEAD")); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "unavailable")
	var diagnostics strings.Builder
	recovered, err := r.reviewProject().prepare(ctx, "second", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "pending approvals were discarded") {
		t.Fatalf("damaged storage recovery: %v, %s", err, diagnostics.String())
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "unavailable")
	if err := applyReviewForTest(ctx, r, recovered, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func TestHostReviewIgnoresMalformedRetentionRef(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	p := prepareReviewForTest(t, r, "first")
	r.run(r.state.retainedReviews(), "update-ref", retainedRefPrefix+"malformed", p.Candidate)
	var diagnostics strings.Builder
	ctx := context.Background()
	recovered, err := r.reviewProject().prepare(ctx, "second", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "ignored a malformed retained review reference") {
		t.Fatalf("malformed retention reference: %v, %s", err, diagnostics.String())
	}
	for _, prepared := range []reviewprotocol.Prepared{p, recovered} {
		if err := applyReviewForTest(ctx, r, prepared, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostReviewRefusesRelayOffRelaunchBeforeGit(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	p := prepareReviewForTest(t, r, "target")
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(r.root, "must-not-run-git")
	marker := filepath.Join(r.root, "git-ran")
	t.Setenv("REVIEW_TEST_GIT_MARKER", marker)
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\n: > \"$REVIEW_TEST_GIT_MARKER\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	m.Git = []byte(wrapper)
	if err := r.state.writeManifest(m); err != nil {
		t.Fatal(err)
	}

	// A relay-off launch rotates the SSH key without publishing a manifest.
	r.write(filepath.Dir(r.sshConfig), "key.pub", "different live generation")
	ctx := context.Background()
	_, err = r.reviewProject().prepare(ctx, "target", io.Discard)
	if !errors.Is(err, errReviewRelayInactive) {
		t.Fatalf("prepare after relay-off launch: %v", err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "without the recorded Git relay")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("review ran Git without a matching relay: %v", err)
	}
	r.expectHostUnchanged()
}

func TestHostReviewRefusesAfterRemoveReview(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")

	ctx := t.Context()
	if err := RemoveReview(ctx, r.state.root, r.git, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The relay directory and retained token still exist at this stage of
	// --clean. Neither command may use them after retirement.
	if _, err := r.reviewProject().prepare(ctx, "main", io.Discard); !errors.Is(err, errNoLaunchManifest) {
		t.Fatalf("prepare after removal: %v", err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, errNoLaunchManifest.Error())
	r.expectHostUnchanged()
}

func TestHostReviewAppliesAfterRegistrationRollback(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")
	if err := os.Remove(filepath.Join(filepath.Dir(r.sshConfig), "key.pub")); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	if err := RemoveReview(ctx, r.state.root, r.git, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatalf("apply after rolling back review remote registration: %v", err)
	}
	if got := r.run(r.project, "rev-parse", "HEAD"); got != p.Candidate {
		t.Fatalf("applied %s, want %s", got, p.Candidate)
	}
}

func TestWorktreeProjectIDMatchesLaunch(t *testing.T) {
	for _, path := range []string{"/projects/plain", "/projects/with spaces", "/projects/équipe-日本語"} {
		cmd := exec.CommandContext(t.Context(), "bash", "-p", "-c",
			`source "$1" && jailbox_project_hash_for_path "$2"`, "jailbox", "../../project/hash.sh", path)
		launch, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("derive launch project ID for %q: %v: %s", path, err, launch)
		}
		if id := worktreeProjectID(path); string(launch) != id+"\n" {
			t.Errorf("project ID for %q: Go %q, launch %q", path, id, launch)
		}
	}
}

func TestHostReviewRefusesRelayOffWorktree(t *testing.T) {
	for _, fromLinked := range []bool{true, false} {
		name := "linked worktree is mounted"
		if fromLinked {
			name = "main checkout is mounted"
		}
		t.Run(name, func(t *testing.T) {
			r := startReviewFixture(t, ModeHold, false)
			main, linked := r.project, filepath.Join(r.root, "linked checkout")
			r.run(main, "worktree", "add", "-qb", "destination", linked)
			peer := linked
			if fromLinked {
				peer, r.project = main, linked
				updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.Project = []byte(linked) })
			}
			r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
			p := prepareReviewForTest(t, r, "destination")
			ctx := context.Background()
			projectState := filepath.Join(r.stateHome, "jailbox", "projects", worktreeProjectID(peer))
			generation := filepath.Join(projectState, "ssh-generation")
			if err := os.MkdirAll(generation, 0700); err != nil {
				t.Fatal(err)
			}
			r.write(generation, "key.pub", "a different public key")
			r.write(generation, "ssh_config", "Host peer\n")
			if !fromLinked {
				// This worktree ran with the relay before its direct mount.
				m, err := r.state.readManifest()
				if err != nil {
					t.Fatal(err)
				}
				m.Project, m.SSHConfig = []byte(peer), []byte(filepath.Join(generation, "ssh_config"))
				other := StateLayout{root: filepath.Join(projectState, "git-relay")}
				if err := os.Mkdir(other.root, 0700); err != nil {
					t.Fatal(err)
				}
				if err := other.writeManifest(m); err != nil {
					t.Fatal(err)
				}
			}
			cause := fmt.Sprintf("worktree %q has a sandbox running without the Git relay; stop that sandbox first", peer)
			if _, err := r.reviewProject().prepare(ctx, "destination", io.Discard); err == nil || err.Error() != cause {
				t.Fatalf("prepare under another worktree's direct mount: %v", err)
			}
			expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, cause)
			if got := r.run(linked, "rev-parse", "HEAD"); got != r.base {
				t.Fatalf("refusal moved the target to %s", got)
			}
			if err := os.Remove(filepath.Join(generation, "ssh_config")); err != nil {
				t.Fatal(err)
			}
			cause = fmt.Sprintf("could not determine sandbox state for worktree %q", peer)
			expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, cause)
			if !fromLinked {
				moved := linked + "-moved"
				if err := os.Rename(linked, moved); err != nil {
					t.Fatal(err)
				}
				cause = fmt.Sprintf("could not resolve worktree %q", linked)
				_, prepareErr := r.reviewProject().prepare(ctx, "destination", io.Discard)
				if err := os.Rename(moved, linked); err != nil {
					t.Fatal(err)
				}
				if prepareErr == nil || !strings.Contains(prepareErr.Error(), cause) {
					t.Fatalf("prepare with missing linked worktree: %v", prepareErr)
				}
			}

			if err := os.RemoveAll(generation); err != nil {
				t.Fatal(err)
			}
			if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
				t.Fatalf("apply after the other sandbox stopped: %v", err)
			}
		})
	}
}

func TestHostReviewRefusesWorktreeInsideRelayState(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.run(r.project, "branch", "destination")
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "destination")
	worktree := filepath.Join(r.state.ClonePath(), "linked checkout")
	r.run(r.project, "worktree", "add", "-q", worktree, "destination")

	cause := fmt.Sprintf("worktree %q is inside Git relay state", worktree)
	ctx := t.Context()
	if _, err := r.reviewProject().prepare(ctx, "main", io.Discard); err == nil || !strings.Contains(err.Error(), cause) {
		t.Fatalf("prepare with a worktree inside the sandbox clone: %v", err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, cause)
	if _, err := r.state.checkoutForReview(ctx, r.git, r.project, "refs/heads/destination"); err == nil ||
		!strings.Contains(err.Error(), cause) {
		t.Fatalf("selecting a destination worktree inside the sandbox clone: %v", err)
	}
	if got := r.run(r.project, "rev-parse", "destination"); got != p.Expected {
		t.Fatalf("refusal moved the target to %s", got)
	}
}

func TestHostReviewRefusesIndexFlags(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "added", "approved contents")
	r.sandbox(clone, "add", "added")
	r.sandbox(clone, "commit", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")
	ctx := context.Background()
	for _, flag := range []string{"assume-unchanged", "skip-worktree"} {
		r.run(r.project, "update-index", "--"+flag, "--", "tracked")
		r.write(r.project, "tracked", "local edit")
		if got := r.run(r.project, "status", "--porcelain"); got != "" {
			t.Fatalf("fixture should hide the edit from Git status: %s", got)
		}
		err := applyReviewForTest(ctx, r, p, io.Discard)
		expectReviewRefusal(t, err, reviewprotocol.FixCheckout, fmt.Sprintf("%s set on \"tracked\"", flag))
		expectReviewRefusal(t, err, reviewprotocol.FixCheckout, "git update-index --no-"+flag)
		r.expectHostUnchanged()
		r.run(r.project, "update-index", "--no-"+flag, "--", "tracked")
		r.run(r.project, "restore", "tracked")
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatalf("apply after clearing flags and restoring the edit: %v", err)
	}
}

func TestHostReviewCancellationBeforeWorktreeUpdate(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "approved content")
	r.sandbox(clone, "commit", "-qam", "candidate")
	p := prepareReviewForTest(t, r, "main")
	index := filepath.Join(r.project, ".git", "index")
	file := filepath.Join(r.project, "tracked")
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	indexBefore, fileBefore := read(index), read(file)
	ctx, done, _, cancel := pauseReviewBeforeWorktreeUpdate(t, r, p)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("apply did not report cancellation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("cancelled apply did not finish")
	}
	r.expectHostUnchanged()
	if !bytes.Equal(read(index), indexBefore) || !bytes.Equal(read(file), fileBefore) {
		t.Fatal("cancellation changed the host index or working file")
	}
}

func TestHostReviewRechecksBasesBeforeWorktreeUpdate(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	clone := r.state.ClonePath()
	upstream := r.advance(r.upstream, "main", "trusted upstream")
	r.run(clone, "fetch", r.upstream, "main")
	r.sandbox(clone, "reset", "-q", "--hard", upstream)
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")
	ctx, done, release, _ := pauseReviewBeforeWorktreeUpdate(t, r, p)
	r.run(r.upstream, "update-ref", "refs/heads/main", r.base, upstream)
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.state.refreshReviewMirrors(ctx, m, io.Discard); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case err := <-done:
		expectReviewRefusal(t, err, reviewprotocol.ReviewAgain, "no longer in trusted history")
	case <-ctx.Done():
		t.Fatal("apply did not finish after the mirror refresh")
	}
	r.expectHostUnchanged()
}

func updateReviewTestManifest(t *testing.T, r relayFixture, update func(*LaunchManifest)) {
	t.Helper()
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	update(&m)
	if err := r.state.writeManifest(m); err != nil {
		t.Fatal(err)
	}
}

// Pause an already-approved candidate at the checked-out branch's status
// check. The caller can cancel apply or change trust before letting it merge.
func pauseReviewBeforeWorktreeUpdate(t *testing.T, r relayFixture, p reviewprotocol.Prepared) (context.Context, <-chan error, func(), context.CancelFunc) {
	t.Helper()
	gate := filepath.Join(r.root, "status-gate")
	ready, release := gateScript(t, r, gate, fmt.Sprintf("exec '%s' \"$@\"", r.git))
	wrapper := filepath.Join(r.root, "git")
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = --no-optional-locks ] && [ "$4" = status ]; then
  exec '%s' "$@"
fi
exec '%s' "$@"
`, gate, r.git)
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.Git = []byte(wrapper) })
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(stop)
	t.Cleanup(release)
	opCtx, cancel := context.WithCancel(ctx)
	t.Cleanup(cancel)
	done := make(chan error, 1)
	go func() { done <- applyReviewForTest(opCtx, r, p, io.Discard) }()
	for {
		if _, err := os.Stat(ready); err == nil {
			return ctx, done, release, cancel
		}
		select {
		case err := <-done:
			t.Fatalf("apply ended before the worktree check: %v", err)
		case <-ctx.Done():
			t.Fatal("apply did not reach the worktree check")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

func TestHostReviewApplyAfterStopDrainsBeforeDirectMount(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "approved checkout\n")
	r.sandbox(clone, "commit", "-qam", "candidate")
	p := prepareReviewForTest(t, r, "main")

	key := filepath.Join(filepath.Dir(r.sshConfig), "key.pub")
	for _, path := range []string{key, r.sshConfig} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	hook := filepath.Join(r.project, ".git", "hooks", "post-merge")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	ready, release := gateScript(t, r, hook, ":")
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- applyReviewForTest(ctx, r, p, io.Discard) }()
	for {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("apply ended before the approved hook started: %v", err)
		case <-ctx.Done():
			t.Fatal("apply after stop did not reach the approved hook")
		case <-time.After(20 * time.Millisecond):
		}
	}

	// A direct-mount launch publishes fresh credentials and then quiesces
	// the relay before attempting the mount.
	r.write(filepath.Dir(key), "key.pub", "new direct-mount generation")
	r.write(filepath.Dir(r.sshConfig), filepath.Base(r.sshConfig), "Host direct\n")
	blocked, cancelWait := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancelWait()
	if err := Quiesce(blocked, r.state.root, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("quiesce did not wait for Git and its approved hook: %v", err)
	}
	expectReviewRefusal(t, applyReviewForTest(ctx, r, p, io.Discard), reviewprotocol.ReviewAgain, "without the recorded Git relay")
	if _, err := r.reviewProject().prepare(ctx, "main", io.Discard); !errors.Is(err, errReviewRelayInactive) {
		t.Fatalf("prepare under the new direct-mount generation: %v", err)
	}

	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("apply did not finish after the hook returned")
	}
	if err := Quiesce(ctx, r.state.root, io.Discard); err != nil {
		t.Fatalf("launch could not drain the finished apply: %v", err)
	}
	if got := r.run(r.project, "rev-parse", "HEAD"); got != p.Candidate {
		t.Fatalf("applied %s, want %s", got, p.Candidate)
	}
}
