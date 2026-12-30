package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/privatefile"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/hostinputs"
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
	installReviewHelper(t, r)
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
	return r.reviewProject().apply(ctx, ReviewRequest{Branch: string(p.Branch), Candidate: p.Candidate, Token: p.Token}, diagnostics)
}

func expectReviewAgain(t *testing.T, err error, cause string) {
	t.Helper()
	var refused reviewAgain
	if !errors.As(err, &refused) || !strings.Contains(refused.Error(), cause) {
		t.Fatalf("wanted review-again containing %q, got %#v", cause, err)
	}
}

func TestHostReviewRecordsExactComparisonsWithoutWritingHostGit(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.Anchors = toBytes([]string{"jailbox.conf"}) })
	clone := r.state.ClonePath()
	r.write(clone, "jailbox.conf", "unapproved contents")
	r.sandbox(clone, "add", "jailbox.conf")
	r.sandbox(clone, "commit", "-qm", "required")
	first := r.sandbox(clone, "rev-parse", "HEAD")
	r.sandbox(clone, "rm", "jailbox.conf")
	r.write(clone, "ordinary", "ordinary work")
	r.sandbox(clone, "add", "ordinary")
	r.sandbox(clone, "commit", "-qm", "ordinary and revert")
	candidate := r.sandbox(clone, "rev-parse", "HEAD")
	p := prepareReviewForTest(t, r, "")
	if string(p.Branch) != "sandbox-work" || string(p.Remote) != "jailbox" || p.Candidate != candidate ||
		len(p.Commits) != 2 || p.Commits[0].ID != first || !p.LaunchInputs ||
		!p.Commits[0].Changes[0].Review || !p.Commits[1].Changes[0].Review {
		t.Fatalf("wrong checked review: %+v", p)
	}
	if want := []reviewprotocol.File{{Path: []byte("jailbox.conf"), Status: "touched"}, {Path: []byte("ordinary"), Status: "touched"}}; !reflect.DeepEqual(p.Files, want) {
		t.Fatalf("wrong review summary: %+v", p.Files)
	}
	r.write(r.project, "tracked", "staged host contents")
	r.run(r.project, "add", "tracked")
	r.write(r.project, "tracked", "unstaged host contents")
	index := filepath.Join(r.project, ".git", "index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "switch", "-q", "main")
	var diagnostics strings.Builder
	if err := applyReviewForTest(t.Context(), r, p, &diagnostics); err != nil || diagnostics.Len() != 0 {
		t.Fatalf("switching checkout should not move reviewed branch: %v, %s", err, &diagnostics)
	}
	r.expectHostUnchanged()
	if after, err := os.ReadFile(index); err != nil || !bytes.Equal(after, before) {
		t.Fatalf("approval changed index: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(r.project, "tracked")); err != nil || string(content) != "unstaged host contents" {
		t.Fatalf("approval changed working files: %s, %v", content, err)
	}
	if _, err := gitCommand(t.Context(), r.git, r.project, "", "cat-file", "-e", candidate).Output(); err == nil {
		t.Fatal("approval copied candidate objects into the host repository")
	}
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	record, ok := readApproval(r.state.approvalsPath(), p.Token, len(candidate))
	if !ok || record.Policy != m.policy().Identity() || record.Candidate != candidate || string(record.Branch) != "sandbox-work" ||
		!reflect.DeepEqual(record.Comparisons, []reviewComparison{{candidate, first}, {first, r.base}}) {
		t.Fatalf("wrong approval record: %+v", record)
	}

	r.sandbox(clone, "switch", "-q", "sandbox-work")
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "later work")
	next := prepareReviewForTest(t, r, "sandbox-work")
	if len(next.Commits) != 1 || next.Commits[0].ID != next.Candidate || next.Candidate == candidate {
		t.Fatalf("already approved comparisons shown again: %+v", next.Commits)
	}
	var moved strings.Builder
	// Prepare two more reviews and move only the reviewed ref before applying.
	same := prepareReviewForTest(t, r, "sandbox-work")
	r.sandbox(clone, "reset", "-q", "--hard", candidate)
	if err := applyReviewForTest(t.Context(), r, next, &moved); err != nil || !strings.Contains(moved.String(), "sandbox branch changed") {
		t.Fatalf("apply after branch movement: %v, %s", err, &moved)
	}
	if err := applyReviewForTest(t.Context(), r, same, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{p.Token, next.Token, same.Token} {
		if _, ok := readApproval(r.state.approvalsPath(), token, len(candidate)); !ok {
			t.Errorf("approval %s did not survive another approval", token)
		}
	}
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
	p := prepareReviewForTest(t, r, "sandbox-work")
	if len(p.Commits) != 1 || p.Commits[0].Parent != upstream {
		t.Fatalf("review did not refresh upstream or excluded wrong history: %+v", p)
	}
	// Lose the only live ref to the completed tip, then fail a different
	// update. Review must use the saved view even after another launch.
	mirror := testCachePath(t, r.state, MirrorCache, "origin")
	r.run(r.upstream, "update-ref", "refs/heads/main", r.base, upstream)
	r.run(r.upstream, "branch", "blocked", "main")
	lock := filepath.Join(mirror, "refs/heads/blocked.lock")
	r.write(mirror, "refs/heads/blocked.lock", "")
	if _, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard); err == nil || !strings.Contains(err.Error(), "could not fetch") {
		t.Fatalf("locked refresh: %v", err)
	}
	if got := r.run(mirror, "rev-parse", "main"); got != r.base {
		t.Fatalf("main did not move: %s", got)
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeDirect, false, PushAllow{})
	if err := os.Rename(r.upstream, r.upstream+".offline"); err != nil {
		t.Fatal(err)
	}
	var diagnostics strings.Builder
	offline, err := r.reviewProject().prepare(context.Background(), "sandbox-work", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "using its last relay copy") || !reflect.DeepEqual(offline.Commits, p.Commits) {
		t.Fatalf("offline review: %v, %s, %+v", err, diagnostics.String(), offline)
	}
	if err := os.Rename(r.upstream+".offline", r.upstream); err != nil {
		t.Fatal(err)
	}
	// Successful retry withdraws trust in the old upstream-only base.
	_ = prepareReviewForTest(t, r, "sandbox-work")
	expectReviewAgain(t, applyReviewForTest(context.Background(), r, p, io.Discard), "no longer trusted or approved")
	// A real direct push updates the remote. Later review does not show
	// already published commits as new, and the earlier token still works.
	r.sandbox(clone, "push", "origin", "HEAD:refs/heads/work")
	known := prepareReviewForTest(t, r, "sandbox-work")
	if known.Candidate != p.Candidate || len(known.Commits) != 0 {
		t.Fatalf("already published history reported as new: %+v", known)
	}
	for _, approved := range []reviewprotocol.Prepared{p, known} {
		if err := applyReviewForTest(context.Background(), r, approved, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
	if r.upstreamRef(r.upstream, "refs/heads/main") != r.base || r.upstreamRef(r.upstream, "refs/heads/work") != p.Candidate {
		t.Fatal("review pushed to the remote")
	}
}

func TestHostReviewConcurrentPreparationsAndApprovalRetry(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	type response struct {
		prepared reviewprotocol.Prepared
		err      error
	}
	responses := make(chan response, 2)
	for range 2 {
		go func() {
			prepared, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard)
			responses <- response{prepared, err}
		}()
	}
	first, second := <-responses, <-responses
	if first.err != nil || second.err != nil || first.prepared.Token == second.prepared.Token {
		t.Fatalf("concurrent preparations: %+v, %+v", first, second)
	}
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- applyReviewForTest(t.Context(), r, first.prepared, io.Discard) }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if err := os.RemoveAll(r.state.retainedReviews()); err != nil {
		t.Fatal(err)
	}
	if err := applyReviewForTest(t.Context(), r, first.prepared, io.Discard); err != nil {
		t.Fatalf("record alone did not allow the retry: %v", err)
	}
	expectReviewAgain(t, applyReviewForTest(t.Context(), r, second.prepared, io.Discard), "unavailable")
	r.expectHostUnchanged()
}

func TestHostReviewRetentionExpiryAndDamage(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "review candidate")
	p := prepareReviewForTest(t, r, "sandbox-work")
	ctx := context.Background()
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	repo := r.state.retainedReviews()
	preparedAt := time.Now().Add(-reviewLifetime)
	old, err := saveReview(ctx, r.git, repo, p, reviewSelection{Policy: m.policy().Identity(), Comparisons: []reviewComparison{{p.Candidate, r.base}}}, preparedAt)
	if err != nil {
		t.Fatal(err)
	}
	p.Token = old
	if err := r.state.pruneReviews(ctx, m, preparedAt.Add(reviewLifetime), io.Discard); err != nil {
		t.Fatal(err)
	}
	if _, err := loadReview(ctx, r.git, repo, ReviewRequest{Branch: string(p.Branch), Candidate: p.Candidate, Token: old}); err != nil {
		t.Fatalf("exactly seven days should still be retained: %v", err)
	}
	if err := r.state.pruneReviews(ctx, m, preparedAt.Add(reviewLifetime+time.Nanosecond), io.Discard); err != nil {
		t.Fatal(err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), "unavailable")

	p = prepareReviewForTest(t, r, "sandbox-work")
	_, tag, _ := parseReviewToken(p.Token, len(p.Candidate))
	if err := os.Remove(filepath.Join(repo, "objects", tag[:2], tag[2:])); err != nil {
		t.Fatal(err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), "damaged")
	recovered := prepareReviewForTest(t, r, "sandbox-work")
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
	result, err := CheckHistory(ctx, f.git, f.repo, candidate, []string{left, right}, policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := reviewprotocol.Prepared{Candidate: candidate}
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
	if len(p.Files) != 2 || string(p.Files[0].Path) != "policy" {
		t.Fatalf("approval summary differs from the chosen comparison: %+v", p.Files)
	}
}

func TestHostReviewStoppedDetachedAndProtected(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	ctx := t.Context()
	refused := func(branch, cause string) {
		t.Helper()
		_, err := r.reviewProject().prepare(ctx, branch, io.Discard)
		if err == nil || !strings.Contains(err.Error(), cause) {
			t.Fatalf("expected %q: %v", cause, err)
		}
	}
	r.sandbox(clone, "checkout", "-q", "--detach")
	refused("", "detached HEAD")
	refused("absent", "does not exist")
	if p := prepareReviewForTest(t, r, "sandbox-work"); string(p.Branch) != "sandbox-work" || p.Candidate != r.base {
		t.Fatalf("named branch from detached HEAD: %+v", p)
	}
	r.sandbox(clone, "switch", "-q", "sandbox-work")
	r.write(clone, "protected", "unapproved")
	r.sandbox(clone, "commit", "-qam", "locked")
	refused("", "read-only")
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	refused("sandbox-work", "stopped")
}

func TestHostReviewInterruptedRefreshPreservesCompletedCopy(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	base := prepareReviewForTest(t, r, "sandbox-work")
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
	script := filepath.Join(r.root, "gate-upload-pack")
	ready, release := gateScript(t, r, script, "exec git-upload-pack \"$@\"")
	defer release()
	r.run(r.project, "config", "remote.origin.uploadpack", script)
	r.relaunch(ModeHold, true, PushAllow{})
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	opCtx, interrupt := context.WithCancel(ctx)
	defer interrupt()
	done := make(chan error, 1)
	go func() {
		_, err := r.reviewProject().prepare(opCtx, "sandbox-work", io.Discard)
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
	next := prepareReviewForTest(t, r, "sandbox-work")
	if base.Candidate != next.Candidate {
		t.Fatal("interruption changed the sandbox branch")
	}
}

func TestHostReviewRetainedObjectsSurviveReviewCacheRecovery(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "candidate to retain")
	r.sandbox(clone, "commit", "-qam", "candidate")
	p := prepareReviewForTest(t, r, "sandbox-work")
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
	serve := prepareReviewForTest(t, r, "sandbox-work")
	if serve.Candidate != r.base {
		t.Fatal("later preparation selected the wrong candidate")
	}
	served, _ := r.state.CachePath(ServedCache, "")
	hold := r.state.retainedReviews()
	r.run(hold, "gc", "--prune=now")
	if refs, err := branchTips(ctx, r.git, served); err != nil || len(refs) != 0 {
		t.Fatalf("preparation published refs to the review remote: %+v %v", refs, err)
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
	checked, err := CheckHistory(ctx, f.git, f.repo, candidate, []string{base}, policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	p := reviewprotocol.Prepared{Candidate: candidate}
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
	checked, err = CheckHistory(ctx, f.git, f.repo, candidate, []string{base}, policy, nil)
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
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReviewPaths = toBytes([]string{"tracked"}) })
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "requires approval")
	r.sandbox(clone, "commit", "-qam", "review")
	ctx := t.Context()
	approved := prepareReviewForTest(t, r, "sandbox-work")
	if err := applyReviewForTest(ctx, r, approved, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "later work")
	pending := prepareReviewForTest(t, r, "sandbox-work")
	if err := os.Remove(filepath.Join(r.state.retainedReviews(), "HEAD")); err != nil {
		t.Fatal(err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, pending, io.Discard), "unavailable")
	var diagnostics strings.Builder
	recovered, err := r.reviewProject().prepare(ctx, "sandbox-work", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "pending approvals were discarded") {
		t.Fatalf("damaged storage recovery: %v, %s", err, &diagnostics)
	}
	if len(recovered.Commits) != 1 || recovered.Commits[0].ID != pending.Candidate {
		t.Fatalf("retention recovery lost the earlier approval: %+v", recovered.Commits)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, pending, io.Discard), "unavailable")
	for _, review := range []reviewprotocol.Prepared{approved, recovered} {
		if err := applyReviewForTest(ctx, r, review, io.Discard); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHostReviewIgnoresMalformedRetentionRef(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	p := prepareReviewForTest(t, r, "sandbox-work")
	r.run(r.state.retainedReviews(), "update-ref", retainedRefPrefix+"malformed", p.Candidate)
	r.write(r.state.retainedReviews(), retainedRefPrefix+"broken", "garbage\n")
	var diagnostics strings.Builder
	ctx := context.Background()
	recovered, err := r.reviewProject().prepare(ctx, "sandbox-work", &diagnostics)
	if err != nil || !strings.Contains(diagnostics.String(), "ignored a malformed retained review reference") || !strings.Contains(diagnostics.String(), "ignored unreadable retained review references") {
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
	p := prepareReviewForTest(t, r, "sandbox-work")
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
	_, err = r.reviewProject().prepare(ctx, "sandbox-work", io.Discard)
	if !errors.Is(err, errReviewRelayInactive) {
		t.Fatalf("prepare after relay-off launch: %v", err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), "without the recorded Git relay")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("review ran Git without a matching relay: %v", err)
	}
	r.expectHostUnchanged()
}

func TestHostReviewApplyAfterStopDrainsBeforeDirectMount(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "reviewed change\n")
	r.sandbox(clone, "commit", "-qam", "candidate")
	p := prepareReviewForTest(t, r, "sandbox-work")

	key := filepath.Join(filepath.Dir(r.sshConfig), "key.pub")
	for _, path := range []string{key, r.sshConfig} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}

	gate := filepath.Join(r.root, "hold-host-history")
	ready, release := gateScript(t, r, gate, `exec "$RELAY_TEST_HOST_GIT" "$@"`)
	t.Setenv("RELAY_TEST_HOST_GIT", r.git)
	t.Setenv("RELAY_TEST_HOST_GIT_GATE", gate)
	t.Setenv("RELAY_TEST_HOST_PROJECT", r.project)
	wrapper := filepath.Join(r.root, "review-git")
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
case "$PWD $* " in
    "$RELAY_TEST_HOST_PROJECT "*' for-each-ref '*) exec "$RELAY_TEST_HOST_GIT_GATE" "$@" ;;
esac
exec "$RELAY_TEST_HOST_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.Git = []byte(wrapper) })

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	done := make(chan struct{})
	var applyErr error
	go func() {
		defer close(done)
		applyErr = applyReviewForTest(ctx, r, p, io.Discard)
	}()
	defer func() {
		release()
		cancel()
		<-done
	}()

	for {
		if _, err := os.Stat(ready); err == nil {
			break
		} else if !os.IsNotExist(err) {
			t.Fatal(err)
		}
		select {
		case <-done:
			t.Fatalf("apply ended before reading host history: %v", applyErr)
		case <-ctx.Done():
			t.Fatal("apply after stop did not reach Git's host history read")
		case <-time.After(20 * time.Millisecond):
		}
	}

	// A direct-mount launch publishes fresh credentials, then waits for
	// existing admissions to finish before mounting the host checkout.
	r.write(filepath.Dir(key), "key.pub", "new direct-mount generation")
	r.write(filepath.Dir(r.sshConfig), filepath.Base(r.sshConfig), "Host direct\n")
	blocked, cancelWait := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancelWait()
	if err := Quiesce(blocked, r.state.root, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("quiesce did not wait for the in-flight host Git read: %v", err)
	}

	refuse, cancelRefuse := context.WithTimeout(ctx, time.Second)
	defer cancelRefuse()
	expectReviewAgain(t, applyReviewForTest(refuse, r, p, io.Discard), "without the recorded Git relay")
	if _, err := r.reviewProject().prepare(refuse, "sandbox-work", io.Discard); !errors.Is(err, errReviewRelayInactive) {
		t.Fatalf("prepare under the new direct-mount generation: %v", err)
	}

	release()
	select {
	case <-done:
		if applyErr != nil {
			t.Fatal(applyErr)
		}
	case <-ctx.Done():
		t.Fatal("apply did not finish after the Git read returned")
	}
	if err := Quiesce(ctx, r.state.root, io.Discard); err != nil {
		t.Fatalf("launch could not drain the finished apply: %v", err)
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatalf("the completed record did not allow a retry: %v", err)
	}
	r.expectHostUnchanged()
}

func TestHostReviewRefusesAfterRemoveReview(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "candidate")
	p := prepareReviewForTest(t, r, "main")

	ctx := t.Context()
	emptyPodman(t)
	if err := RemoveReview(ctx, r.state.root, r.git, true, io.Discard); err != nil {
		t.Fatal(err)
	}
	// The relay directory and retained token still exist at this stage of
	// --clean. Neither command may use them after retirement.
	if _, err := r.reviewProject().prepare(ctx, "main", io.Discard); !errors.Is(err, errNoLaunchManifest) {
		t.Fatalf("prepare after removal: %v", err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), errNoLaunchManifest.Error())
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
	emptyPodman(t)
	if err := RemoveReview(ctx, r.state.root, r.git, false, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := applyReviewForTest(ctx, r, p, io.Discard); err != nil {
		t.Fatalf("apply after rolling back review remote registration: %v", err)
	}
	r.expectHostUnchanged()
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
			p := prepareReviewForTest(t, r, "sandbox-work")
			ctx := context.Background()
			projectState := filepath.Join(r.stateHome, "jailbox", "projects", hostinputs.ProjectID(peer))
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
			if _, err := r.reviewProject().prepare(ctx, "sandbox-work", io.Discard); err == nil || err.Error() != cause {
				t.Fatalf("prepare under another worktree's direct mount: %v", err)
			}
			expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), cause)
			if got := r.run(linked, "rev-parse", "HEAD"); got != r.base {
				t.Fatalf("refusal moved the target to %s", got)
			}
			if err := os.Remove(filepath.Join(generation, "ssh_config")); err != nil {
				t.Fatal(err)
			}
			cause = fmt.Sprintf("could not determine sandbox state for worktree %q", peer)
			expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), cause)
			if !fromLinked {
				moved := linked + "-moved"
				if err := os.Rename(linked, moved); err != nil {
					t.Fatal(err)
				}
				cause = fmt.Sprintf("could not resolve worktree %q", linked)
				_, prepareErr := r.reviewProject().prepare(ctx, "sandbox-work", io.Discard)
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
	p := prepareReviewForTest(t, r, "sandbox-work")
	worktree := filepath.Join(r.state.ClonePath(), "linked checkout")
	r.run(r.project, "worktree", "add", "-q", worktree, "destination")

	cause := fmt.Sprintf("worktree %q is inside Git relay state", worktree)
	ctx := t.Context()
	if _, err := r.reviewProject().prepare(ctx, "main", io.Discard); err == nil || !strings.Contains(err.Error(), cause) {
		t.Fatalf("prepare with a worktree inside the sandbox clone: %v", err)
	}
	expectReviewAgain(t, applyReviewForTest(ctx, r, p, io.Discard), cause)
	if got := r.run(r.project, "rev-parse", "destination"); got != r.base {
		t.Fatalf("refusal moved the host branch to %s", got)
	}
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

func TestApprovalPublicationAcrossEndpoints(t *testing.T) {
	r := startReviewFixture(t, ModeDirect, true)
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReviewPaths = toBytes([]string{"review"}) })
	clone := r.state.ClonePath()
	r.write(clone, "review", "first review")
	r.sandbox(clone, "add", "review")
	r.sandbox(clone, "commit", "-qm", "review-required change")
	required := r.sandbox(clone, "rev-parse", "HEAD")
	r.write(clone, "ordinary", "next change")
	r.sandbox(clone, "add", "ordinary")
	r.sandbox(clone, "commit", "-qm", "writable child")
	candidate := r.sandbox(clone, "rev-parse", "HEAD")
	ref := "refs/heads/sandbox-work"
	check := func(reason string) {
		t.Helper()
		for _, remote := range []string{"jailbox-check", "origin"} {
			out, err := r.try(clone, "push", "--porcelain", remote, "HEAD:"+ref)
			if reason == "" {
				if err != nil {
					t.Fatalf("%s refused %s: %s", remote, candidate, out)
				}
			} else {
				r.expectRefused(out, err, reason)
				if remote == "jailbox-check" && reason == "review-required path" && !strings.Contains(out, "("+forwardproto.CheckNeedsApproval) {
					t.Fatalf("approval-only check lacks its protocol result: %s", out)
				}
			}
		}
	}
	fetch := func(reason string) {
		t.Helper()
		cmd := gitCommand(t.Context(), r.git, r.project, "jailbox", "fetch", "--prune", "jailbox")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("review fetch failed: %v: %s", err, out)
		}
		got := r.upstreamRef(r.project, "refs/remotes/jailbox/sandbox-work")
		if reason == "" {
			if got != candidate {
				t.Fatalf("fetch did not deliver %s: %s", candidate, out)
			}
		} else {
			for _, part := range []string{`not serving branch "sandbox-work"`, required, reason + ` "review"`} {
				if got != "" || !bytes.Contains(out, []byte(part)) {
					t.Fatalf("fetch did not withhold the branch and report %q: %s", part, out)
				}
			}
		}
	}

	check("review-required path")
	fetch("review-required path")
	p := prepareReviewForTest(t, r, "sandbox-work")
	if p.Candidate != candidate || len(p.Commits) != 2 {
		t.Fatalf("withheld history could not be reviewed: %+v", p)
	}
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReadOnly = toBytes([]string{"protected", "unrelated"}) })
	expectReviewAgain(t, applyReviewForTest(t.Context(), r, p, io.Discard), "path policy has changed")
	expectMissing(t, filepath.Join(r.state.approvalsPath(), p.Token))
	updateReviewTestManifest(t, r, func(m *LaunchManifest) {
		m.ReadOnly = toBytes([]string{"protected"})
		m.Allow.Delete = true // An unrelated launch setting changed.
	})
	if err := applyReviewForTest(t.Context(), r, p, io.Discard); err != nil {
		t.Fatal(err)
	}

	// A stopped fetch can deliver a previously withheld candidate, from
	// private incoming objects retained by preparation.
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	fetch("")
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReadOnly = toBytes([]string{"protected", "unrelated"}) })
	check("review-required path")
	fetch("review-required path")
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReadOnly = toBytes([]string{"protected"}) })
	fetch("")
	for _, hidden := range []bool{false, true} {
		r.relaunch(ModeDirect, false, PushAllow{})
		reason := "read-only path"
		updateReviewTestManifest(t, r, func(m *LaunchManifest) {
			m.ReviewPaths = toBytes([]string{"review"})
			if hidden {
				m.Hidden = toBytes([]string{"review"})
			} else {
				m.ReadOnly = toBytes([]string{"protected", "review"})
			}
		})
		if hidden {
			reason = "hidden path"
		}
		check(reason)
		fetch(reason)
	}

	updateReviewTestManifest(t, r, func(m *LaunchManifest) {
		m.ReadOnly, m.Hidden = toBytes([]string{"protected"}), nil
	})
	fetch("")
	path := filepath.Join(r.state.approvalsPath(), p.Token)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	check("review-required path")
	// Even a branch we have already served is withheld while stopped when
	// its approval cannot be read.
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	fetch("review-required path")
	if err := privatefile.Write(r.state.approvalsPath(), p.Token, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	fetch("review-required path")
	if err := privatefile.Write(r.state.approvalsPath(), p.Token, data, 0600); err != nil {
		t.Fatal(err)
	}
	fetch("")
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check("")
	if got := r.upstreamRef(r.upstream, ref); got != candidate {
		t.Fatalf("direct push delivered %s, want %s", got, candidate)
	}
}

func TestApprovedTipDoesNotTrustItsBase(t *testing.T) {
	r := startReviewFixture(t, ModeDirect, true)
	updateReviewTestManifest(t, r, func(m *LaunchManifest) { m.ReviewPaths = toBytes([]string{"tracked", "review"}) })
	clone := r.state.ClonePath()
	base := r.advance(r.upstream, "main", "review-required but trusted upstream contents")
	r.sandbox(clone, "fetch", "origin")
	r.sandbox(clone, "reset", "--hard", base)
	r.write(clone, "review", "requires review")
	r.sandbox(clone, "add", "review")
	r.sandbox(clone, "commit", "-qm", "needs approval")
	p := prepareReviewForTest(t, r, "sandbox-work")
	pending := prepareReviewForTest(t, r, "sandbox-work")
	if len(p.Commits) != 1 || p.Commits[0].Parent != base {
		t.Fatalf("upstream base was not trusted: %+v", p)
	}
	if err := applyReviewForTest(t.Context(), r, p, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.run(r.upstream, "update-ref", "refs/heads/main", r.base, base)
	again := prepareReviewForTest(t, r, "sandbox-work")
	expectReviewAgain(t, applyReviewForTest(t.Context(), r, pending, io.Discard), "no longer trusted or approved")
	expectMissing(t, filepath.Join(r.state.approvalsPath(), pending.Token))
	if len(again.Commits) != 1 || again.Commits[0].ID != base {
		t.Fatalf("review did not show newly untrusted base: %+v", again)
	}
	cmd := gitCommand(t.Context(), r.git, r.project, "jailbox", "ls-remote", "jailbox", "refs/heads/sandbox-work")
	out, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte(base+" changes review-required path")) ||
		bytes.Contains(out, []byte(p.Candidate+"\trefs/heads")) {
		t.Fatalf("fetch used trust from an approval: %v, %s", err, out)
	}
	for _, remote := range []string{"jailbox-check", "origin"} {
		output, err := r.try(clone, "push", remote, "HEAD:refs/heads/sandbox-work")
		r.expectRefused(output, err, base[:12]+` changes review-required path "tracked"`)
	}
	if err := applyReviewForTest(t.Context(), r, again, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := applyReviewForTest(t.Context(), r, pending, io.Discard); err != nil {
		t.Fatalf("approval refused the previously trusted base after it was separately approved: %v", err)
	}
	none := prepareReviewForTest(t, r, "sandbox-work")
	if len(none.Commits) != 0 {
		t.Fatalf("both approvals should be in effect: %+v", none)
	}
}

func TestRetainedObjectVerificationDetectsCorruptBlob(t *testing.T) {
	f := newHistoryFixture(t)
	candidate := f.commit(map[string]string{"review": "checked contents"})
	blob := f.run("", "rev-parse", candidate+":review")
	path := filepath.Join(f.repo, "objects", blob[:2], blob[2:])
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := verifyRetainedObjects(t.Context(), f.git, f.repo, candidate); err == nil {
		t.Fatal("corrupt retained blob passed verification")
	}
}

func TestReviewEnforcesLaunchedGitPrograms(t *testing.T) {
	r := startReviewFixture(t, ModeHold, true)
	marker := filepath.Join(r.root, "program-ran")
	script := filepath.Join(r.root, "local-upload")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntouch '"+marker+"'\nexec git-upload-pack \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r.run(r.project, "config", "remote.origin.uploadpack", script)
	prepareReviewForTest(t, r, "sandbox-work")
	expectMissing(t, marker)
	r.relaunch(ModeHold, true, PushAllow{})
	prepareReviewForTest(t, r, "sandbox-work")
	if err := os.Remove(marker); err != nil {
		t.Fatal(err)
	}
	r.run(r.project, "config", "remote.origin.uploadpack", script+" changed")
	_, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard)
	if !errors.Is(err, errScope) {
		t.Fatalf("review accepted replacement settings: %v", err)
	}
	expectMissing(t, marker)
}

func TestDirectPushRejectsCredentialOnlyRewrite(t *testing.T) {
	r := newRelayFixture(t, ModeDirect, false)
	global := os.Getenv("RELAY_TEST_GLOBAL")
	set := func(user string) {
		r.run(r.root, "config", "--file", global, "url.https://"+user+"@example.invalid/repo?token=PRIVATE.pushInsteadOf", r.upstream)
	}
	set("before")
	r.relaunch(ModeDirect, false, PushAllow{})
	if err := os.WriteFile(global, nil, 0600); err != nil {
		t.Fatal(err)
	}
	set("after")
	output, err := r.try(r.state.ClonePath(), "push", "origin", "HEAD:refs/heads/test")
	r.expectRefused(output, err, "Git permissions changed")
	for _, word := range []string{"PRIVATE", "before@", "after@", "example.invalid"} {
		if strings.Contains(output, word) {
			t.Fatal("sensitive address in push diagnostic")
		}
	}
}

func TestInitialCloneDirtyWarning(t *testing.T) {
	for _, kind := range []string{"clean", "untracked", "staged", "unstaged"} {
		t.Run(kind, func(t *testing.T) {
			f := newCloneFixture(t)
			isolatedRegistrationConfig(t, f.root)
			dir := filepath.Join(f.root, "relay")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			switch kind {
			case "untracked":
				f.write(f.project, "new", "untracked")
			case "staged":
				f.write(f.project, "new", "staged")
				f.run(f.project, "-c", "core.fsmonitor=", "add", "new")
			case "unstaged":
				f.write(f.project, "tracked", "unstaged")
			}
			marker := filepath.Join(f.root, "ran")
			f.run(f.project, "config", "core.fsmonitor", "touch "+marker)
			f.run(f.project, "config", "filter.probe.clean", "touch "+marker+"; cat")
			if err := os.MkdirAll(filepath.Join(f.project, ".git/info"), 0700); err != nil {
				t.Fatal(err)
			}
			f.write(f.project, ".git/info/attributes", "tracked filter=probe\n")
			for i := range 2 {
				var out bytes.Buffer
				if err := PrepareSandboxClone(t.Context(), dir, f.git, f.project, &out); err != nil {
					t.Fatal(err)
				}
				if strings.Contains(out.String(), "Only committed work") != (kind != "clean" && i == 0) {
					t.Fatalf("wrong notice: %s", out.String())
				}
				expectMissing(t, marker)
			}
		})
	}
}

func TestReviewInspectionRetry(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "pending")
	p := prepareReviewForTest(t, r, "sandbox-work")
	repo := r.state.retainedReviews()
	restore := breakCacheConfig(t, repo)
	r.sandbox(clone, "commit", "--allow-empty", "-qm", "next")
	_, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard)
	if err == nil || !strings.Contains(err.Error(), repo) || !strings.Contains(err.Error(), "docs/development.md") {
		t.Errorf("missing recovery advice: %v", err)
	}
	restore()
	// An unsuccessful listing must not prune even a complete-looking result.
	m, err := r.state.readManifest()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(r.root, "fail-list")
	t.Setenv("TEST_NATIVE_GIT", r.git)
	if err := os.WriteFile(wrapper, []byte(`#!/bin/sh
"$TEST_NATIVE_GIT" "$@" || exit 1
for arg do
    if [ "$arg" = for-each-ref ]; then exit 1; fi
done
exit 0
`), 0700); err != nil {
		t.Fatal(err)
	}
	m.Git = []byte(wrapper)
	if err := r.state.pruneReviews(t.Context(), m, time.Now().Add(2*reviewLifetime), io.Discard); err == nil || !strings.Contains(err.Error(), "retained review references") {
		t.Fatalf("listing failure: %v", err)
	}
	if err := applyReviewForTest(t.Context(), r, p, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func breakCacheConfig(t *testing.T, repo string) func() {
	t.Helper()
	path := filepath.Join(repo, "config")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	write := func(contents []byte) {
		if err := os.WriteFile(path, contents, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write([]byte("[private-invalid\n"))
	return func() { write(data) }
}

func TestRelayCacheBackupRecovery(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	clone := r.state.ClonePath()
	r.write(clone, "tracked", "approved change")
	r.sandbox(clone, "commit", "-qam", "unpublished")
	p := prepareReviewForTest(t, r, "sandbox-work")
	if err := applyReviewForTest(t.Context(), r, p, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.write(clone, "tracked", "uncommitted edit")
	incoming := testCachePath(t, r.state, IncomingCache, "")
	breakCacheConfig(t, incoming)
	_, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard)
	if err == nil || !strings.Contains(err.Error(), incoming) || !strings.Contains(err.Error(), "docs/development.md") || strings.Contains(err.Error(), "private-invalid") {
		t.Fatalf("wrong recovery advice: %v", err)
	}
	out, err := r.try(clone, "fetch", "jailbox-check")
	if err == nil || strings.Contains(out, r.root) || strings.Contains(out, "private-invalid") {
		t.Fatalf("unsafe sandbox response: %v %s", err, out)
	}
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(r.root, "backup")
	if err := os.Mkdir(backup, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(incoming, filepath.Join(backup, "incoming")); err != nil {
		t.Fatal(err)
	}
	if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeHold, false, PushAllow{})
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	again := prepareReviewForTest(t, r, "sandbox-work")
	if again.Candidate != p.Candidate || len(again.Commits) != 0 || !r.state.hasApproval(ReviewRequest{Branch: "sandbox-work", Candidate: p.Candidate, Token: p.Token}) {
		t.Fatal("lost unpublished work or approval")
	}
	r.expectFile(clone, "tracked", "uncommitted edit")
	r.expectFile(backup, "incoming/config", "[private-invalid\n")
}

func TestApprovalIgnoresPartialSnapshot(t *testing.T) {
	r := startReviewFixture(t, ModeHold, false)
	r.sandbox(r.state.ClonePath(), "commit", "--allow-empty", "-qm", "pending")
	p := prepareReviewForTest(t, r, "sandbox-work")
	incoming := testCachePath(t, r.state, IncomingCache, "")
	for _, path := range []string{r.sshConfig, filepath.Join(incoming, branchSnapshotFile)} {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	r.run(incoming, "update-ref", "-d", "refs/heads/sandbox-work")
	var out strings.Builder
	if err := applyReviewForTest(t.Context(), r, p, &out); err != nil || strings.Contains(out.String(), "snapshot has changed") {
		t.Fatal(err, out.String())
	}
}

func TestReviewLimitNamesLargestRequiredChange(t *testing.T) {
	f := newHistoryFixture(t)
	name := "review/last\n\x1b\xff"
	base := f.commit(map[string]string{name: strings.Repeat("a", 5<<20)})
	// The largest required change comes after the overflow, and
	// neither side alone is as large as the first file.
	candidate := f.commit(map[string]string{
		"review/first":  strings.Repeat("b", 9<<20),
		"review/first2": strings.Repeat("e", 8<<20),
		name:            strings.Repeat("c", 6<<20),
		"ordinary":      strings.Repeat("d", 12<<20),
	}, base)
	policy := pathpolicy.PathPolicy{RootWritable: true, Review: []string{"review"}}
	checked, err := CheckHistory(t.Context(), f.git, f.repo, candidate, []string{base}, policy, nil)
	if err != nil {
		t.Fatal(err)
	}
	err = describeReview(t.Context(), f.git, f.repo, policy, checked, &reviewprotocol.Prepared{})
	if err == nil || !strings.Contains(err.Error(), `"review/last\n\x1b\xff" (11534336 bytes`) || !strings.Contains(err.Error(), "Review earlier commits first or make the change on the host") {
		t.Fatalf("overflow advice: %v", err)
	}
}
