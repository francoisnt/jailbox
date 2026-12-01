package gitrelay

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestReviewPublishesOnlyCheckedBranches(t *testing.T) {
	f := newHistoryFixture(t)
	ctx := context.Background()
	policy := PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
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
		got, err := PublishCheckedBranches(ctx, f.git, f.repo, served, destination, policy)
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
	check([]string{base}, RejectedBranch{"refs/heads/bad", []Violation{{bad, "policy"}}})
	assertTips(map[string]string{"refs/heads/good": good})
	assertAbsent(bad)
	assertAbsent(badBlob)
	assertIndependentObjectStores(t, filepath.Join(f.repo, "objects"), filepath.Join(served, "objects"))
	// A failed check cannot publish any refs or even copy candidate objects.
	newGood := f.commit(map[string]string{"policy": "initial", "notes": "new branch"}, good)
	f.run("", "update-ref", "refs/heads/new-good", newGood)
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{strings.Repeat("f", 40)}, policy); err == nil {
		t.Fatal("missing destination history was accepted")
	}
	assertTips(map[string]string{"refs/heads/good": good})
	assertAbsent(newGood)
	// A previously checked branch must be pruned if new history is refused.
	newBad := f.commit(map[string]string{"policy": "second unchecked change", "notes": "good"}, good)
	f.run("", "update-ref", "refs/heads/good", newBad)
	f.run("", "update-ref", "-d", "refs/heads/bad")
	check([]string{base, good}, RejectedBranch{"refs/heads/good", []Violation{{newBad, "policy"}}})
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
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, f.repo, []string{base}, policy); err == nil {
		t.Fatal("shared incoming and served storage accepted")
	}
	// Even a previously checked served state cannot borrow incoming storage.
	if err := os.WriteFile(filepath.Join(served, "objects", "info", "alternates"), []byte(filepath.Join(f.repo, "objects")+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishCheckedBranches(ctx, f.git, f.repo, served, []string{base}, policy); err == nil {
		t.Fatal("alternate served storage accepted")
	}
}
