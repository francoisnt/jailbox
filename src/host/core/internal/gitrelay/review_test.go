package gitrelay

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func TestReviewPublishesOnlyCheckedBranches(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
	base := f.commit(map[string]string{"policy": "initial"})
	good := f.commit(map[string]string{"policy": "initial", "notes": "good"}, base)
	bad := f.commit(map[string]string{"policy": "unchecked content", "notes": "bad"}, base)
	badBlob := f.run("", "rev-parse", bad+":policy")
	f.run("", "update-ref", "refs/heads/good", good)
	f.run("", "update-ref", "refs/heads/bad", bad)
	served := filepath.Join(filepath.Dir(f.repo), "served.git")
	if err := CreateBareRepository(ctx, f.git, Checkout{Root: f.repo, Commit: base}, served, ""); err != nil {
		t.Fatal(err)
	}
	check := func(destination []string, want ...RejectedBranch) {
		t.Helper()
		got, err := PublishCheckedBranches(ctx, f.git, f.repo, served, destination, nil, policy, nil)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("checked publication: %#v, %v; want %#v", got, err, want)
		}
	}
	assertTips := func(want map[string]string) {
		t.Helper()
		got, err := branchTips(ctx, f.git, served)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("served refs: %v, %v; want %v", got, err, want)
		}
	}
	assertAbsent := func(oid string) {
		t.Helper()
		if _, err := localGit(ctx, f.git, served, "", "cat-file", "-e", oid); err == nil {
			t.Errorf("unchecked object %s was stored in served", oid)
		}
	}
	check([]string{base}, RejectedBranch{"refs/heads/bad", HistoryResult{
		{Commit: bad, Parent: base, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}},
	}})
	assertTips(map[string]string{"refs/heads/good": good})
	assertAbsent(bad)
	assertAbsent(badBlob)
	assertIndependentObjectStores(t, filepath.Join(f.repo, "objects"), filepath.Join(served, "objects"))
	// A failed check cannot publish any refs or even copy candidate objects.
	newGood := f.commit(map[string]string{"policy": "initial", "notes": "new branch"}, good)
	f.run("", "update-ref", "refs/heads/new-good", newGood)
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{strings.Repeat("f", 40)}, nil, policy, nil); err == nil {
		t.Fatal("missing destination history was accepted")
	}
	assertTips(map[string]string{"refs/heads/good": good})
	assertAbsent(newGood)
	// A previously checked branch must be pruned if new history is refused.
	newBad := f.commit(map[string]string{"policy": "second unchecked change", "notes": "good"}, good)
	f.run("", "update-ref", "refs/heads/good", newBad)
	f.run("", "update-ref", "-d", "refs/heads/bad")
	check([]string{base, good}, RejectedBranch{"refs/heads/good", HistoryResult{
		{Commit: newBad, Parent: good, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}},
	}})
	assertTips(map[string]string{"refs/heads/new-good": newGood})
	assertAbsent(newBad)
	assertAbsent(bad)
	if _, err := localGit(ctx, f.git, served, "", "cat-file", "-e", good); err != nil {
		t.Error("previously checked history became unreadable")
	}
	// Deleted incoming branches prune their checked tracking refs as well.
	f.run("", "update-ref", "-d", "refs/heads/good")
	f.run("", "update-ref", "-d", "refs/heads/new-good")
	check([]string{base, good, newGood})
	assertTips(map[string]string{})
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, f.repo, []string{base}, nil, policy, nil); err == nil {
		t.Fatal("shared incoming and served storage accepted")
	}
	// Even a previously checked served state cannot borrow incoming storage.
	if err := os.WriteFile(filepath.Join(served, "objects", "info", "alternates"), []byte(filepath.Join(f.repo, "objects")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{base}, nil, policy, nil); err == nil {
		t.Fatal("alternate served storage accepted")
	}
}

func TestReviewRequiredBranches(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"locked"}, Review: []string{"policy", "config/new"}, Hidden: []string{"private"}}
	base := f.commit(map[string]string{"locked": "original", "policy": "initial"})
	review := f.commit(map[string]string{"locked": "original", "policy": "updated", "config": "replaced"}, base)
	bad := f.commit(map[string]string{"locked": "modified", "policy": "updated"}, base)
	ordinary := f.commit(map[string]string{"locked": "original", "policy": "initial", "notes": "development"}, base)
	hidden := f.commit(map[string]string{"locked": "original", "policy": "initial", "private": "fixture"}, base)
	f.run("", "update-ref", "refs/heads/review", review)
	f.run("", "update-ref", "refs/heads/bad", bad)
	f.run("", "update-ref", "refs/heads/ordinary", ordinary)
	f.run("", "update-ref", "refs/heads/hidden", hidden)
	served := filepath.Join(filepath.Dir(f.repo), "review-required.git")
	if err := CreateBareRepository(ctx, f.git, Checkout{Root: f.repo, Commit: base}, served, ""); err != nil {
		t.Fatal(err)
	}
	var reported HistoryResult
	rejected, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{base}, nil, policy, func(ref string, comparisons HistoryResult) {
		if ref != "refs/heads/review" {
			t.Errorf("reported %s", ref)
		}
		reported = append(reported, comparisons...)
	})
	wantRejected := []RejectedBranch{
		{"refs/heads/bad", HistoryResult{{Commit: bad, Parent: base, Violations: []Violation{{"locked", pathpolicy.ReadOnly}}}}},
		{"refs/heads/hidden", HistoryResult{{Commit: hidden, Parent: base, Violations: []Violation{{"private", pathpolicy.Hidden}}}}},
	}
	if err != nil || !reflect.DeepEqual(rejected, wantRejected) {
		t.Fatalf("review fetch: %v %v", rejected, err)
	}
	if !reflect.DeepEqual(reported, HistoryResult{
		{Commit: review, Parent: base, Violations: []Violation{{"config", pathpolicy.Review}, {"policy", pathpolicy.Review}}},
	}) {
		t.Fatalf("review hits: %v", reported)
	}
	tips, err := branchTips(ctx, f.git, served)
	if err != nil || !reflect.DeepEqual(tips, map[string]string{"refs/heads/review": review, "refs/heads/ordinary": ordinary}) {
		t.Fatalf("served: %v %v", tips, err)
	}
	f.check(review, []string{base}, policy, ReviewFetch,
		CommitComparison{Commit: review, Parent: base, Violations: []Violation{{"config", pathpolicy.Review}, {"policy", pathpolicy.Review}}})
	f.check(review, []string{review}, policy, ReviewFetch)
	for _, tc := range []struct{ tip, reason string }{
		{ordinary, ""}, {review, "review-required path"}, {bad, "read-only path"}, {hidden, "read-only path"},
	} {
		reason, _ := checkProposed(ctx, f.git, f.repo, pushCommand{New: tc.tip, Old: strings.Repeat("0", len(base))}, []string{base}, policy)
		if (tc.reason == "" && reason != "") || !strings.Contains(reason, tc.reason) {
			t.Fatalf("push %s: reason %q, want %q", tc.tip, reason, tc.reason)
		}
	}
}

func TestReviewFetchReportsSelectedMergeComparison(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"locked"}, Review: []string{"policy"}}
	base := f.commit(map[string]string{"locked": "original", "policy": "initial"})
	upstream := f.commit(map[string]string{"locked": "upstream", "policy": "upstream"}, base)
	review := f.commit(map[string]string{"locked": "original", "policy": "local"}, base)
	clean := f.commit(map[string]string{"locked": "upstream", "policy": "upstream", "notes": "integrated"}, review, upstream)
	needsReview := f.commit(map[string]string{"locked": "upstream", "policy": "local"}, review, upstream)
	refused := f.commit(map[string]string{"locked": "new content", "policy": "local"}, review, upstream)
	f.run("", "update-ref", "refs/heads/clean", clean)
	f.run("", "update-ref", "refs/heads/review", needsReview)
	f.run("", "update-ref", "refs/heads/refused", refused)
	served := filepath.Join(filepath.Dir(f.repo), "served.git")
	if err := CreateBareRepository(ctx, f.git, Checkout{Root: f.repo, Commit: base}, served, ""); err != nil {
		t.Fatal(err)
	}
	reported := make(map[string]HistoryResult)
	rejected, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{upstream}, nil, policy, func(ref string, comparisons HistoryResult) {
		reported[ref] = comparisons
	})
	wantRejected := []RejectedBranch{{"refs/heads/refused", HistoryResult{
		{Commit: refused, Parent: review, Violations: []Violation{{"locked", pathpolicy.ReadOnly}}, merge: true},
	}}}
	if err != nil || !reflect.DeepEqual(rejected, wantRejected) {
		t.Fatalf("review fetch: %#v, %v; want %#v", rejected, err, wantRejected)
	}
	earlier := CommitComparison{Commit: review, Parent: base, Violations: []Violation{{"policy", pathpolicy.Review}}}
	wantReported := map[string]HistoryResult{
		"refs/heads/clean": {earlier},
		"refs/heads/review": {
			{Commit: needsReview, Parent: upstream, Violations: []Violation{{"policy", pathpolicy.Review}}, merge: true},
			earlier,
		},
	}
	if !reflect.DeepEqual(reported, wantReported) {
		t.Fatalf("reviewed comparisons: %#v; want %#v", reported, wantReported)
	}
	tips, err := branchTips(ctx, f.git, served)
	if err != nil || !reflect.DeepEqual(tips, map[string]string{"refs/heads/clean": clean, "refs/heads/review": needsReview}) {
		t.Fatalf("served tips: %v, %v", tips, err)
	}
}
