package gitrelay

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func TestPathPolicy(t *testing.T) {
	policy := pathpolicy.PathPolicy{
		RootWritable: false,
		ReadOnly:     []string{"src/private", "src/private/generated/policy", "src/locked/file"},
		Writable:     []string{"src", "src/private/generated"},
		Hidden:       []string{"src/hidden"},
	}
	classifier := policy.Classifier()
	for path, want := range map[string]bool{
		"src/main.go":                    true,
		"src2/main.go":                   false,
		"outside":                        false,
		"src/private":                    false,
		"src/private/readme":             false,
		"src/private2/readme":            true,
		"src/private/generated/out":      true,
		"src/private/generated/policy":   false,
		"src/private/generated/policy/x": false,
		"src/private/generated":          false, // replacing this directory would remove a protected child
		"src/hidden/secret":              false,
		"src/hidden2/ordinary":           true,
		"src/hidden":                     false,
		"src/locked":                     false,
		"src/locked/other":               true,
		"src/locked/file":                false,
		"src":                            false,
	} {
		if got := classifier.Classify(path) == pathpolicy.Writable; got != want {
			t.Errorf("allows(%q) = %t, want %t", path, got, want)
		}
	}
	if (pathpolicy.PathPolicy{}).Classifier().Classify("anything") == pathpolicy.Writable {
		t.Error("a read-only root with no effective writable lanes allowed a change")
	}
	if (pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"config"}}).Classifier().Classify("configuration") != pathpolicy.Writable {
		t.Error("a writable project was denied based on a partial path component")
	}
}

type historyFixture struct {
	t         *testing.T
	git, repo string
	index     string
}

func newHistoryFixture(t *testing.T) historyFixture {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	git, err = filepath.Abs(git)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	fixture := historyFixture{t: t, git: git, repo: filepath.Join(root, "history.git"), index: filepath.Join(root, "index")}
	if err := os.Mkdir(fixture.repo, 0700); err != nil {
		t.Fatal(err)
	}
	fixture.run("", "init", "--bare", "--initial-branch=main", "--object-format=sha1", "--template=")
	return fixture
}

func (f historyFixture) run(input string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command(f.git, append([]string{"--git-dir=" + f.repo}, args...)...)
	cmd.Dir = f.repo
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_INDEX_FILE="+f.index, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid")
	cmd.Stdin = strings.NewReader(input)
	output, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %q: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}

// Build commits entirely from objects and a temporary index. No working tree
// or checkout permission check is involved.
func (f historyFixture) commit(files map[string]string, parents ...string) string {
	f.t.Helper()
	f.run("", "read-tree", "--empty")
	for path, contents := range files {
		blob := f.run(contents, "hash-object", "-w", "--stdin")
		f.run("", "update-index", "--add", "--cacheinfo", "100644", blob, path)
	}
	tree := f.run("", "write-tree")
	args := []string{"commit-tree", tree, "-m", "fixture"}
	for _, parent := range parents {
		args = append(args, "-p", parent)
	}
	return f.run("", args...)
}

func (f historyFixture) check(tip string, destination []string, policy pathpolicy.PathPolicy, approvals approvalIndex, want ...CommitComparison) {
	f.t.Helper()
	got, err := CheckHistory(context.Background(), f.git, f.repo, tip, destination, policy, approvals)
	if err != nil {
		f.t.Fatal(err)
	}
	compare := func(a, b CommitComparison) int {
		return strings.Compare(a.Commit, b.Commit)
	}
	slices.SortFunc(got, compare)
	slices.SortFunc(want, compare)
	if !reflect.DeepEqual(got, HistoryResult(want)) {
		f.t.Errorf("comparisons = %#v, want %#v", got, want)
	}
}

func TestNewHistoryProtection(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy", "protected"}}
	base := f.commit(map[string]string{"policy": "original", "protected/file": "original", "notes": "old"})
	clean := f.commit(map[string]string{"policy": "original", "protected/file": "original", "notes": "new"}, base)
	bad := f.commit(map[string]string{"policy": "changed", "protected/file": "original", "notes": "new"}, clean)
	reverted := f.commit(map[string]string{"policy": "original", "protected/file": "original", "notes": "new"}, bad)
	deleted := f.commit(map[string]string{"policy": "original", "notes": "new", "ordinary/file": "original"}, clean)
	// A ref elsewhere in this object store is not part of the destination.
	f.run("", "update-ref", "refs/heads/other-destination", bad)
	f.check(clean, []string{base}, policy, nil, CommitComparison{Commit: clean, Parent: base})
	f.check(bad, []string{base}, policy, nil,
		CommitComparison{Commit: bad, Parent: clean, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: clean, Parent: base})
	f.check(reverted, []string{base}, policy, nil,
		CommitComparison{Commit: bad, Parent: clean, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: reverted, Parent: bad, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: clean, Parent: base})
	f.check(deleted, []string{base}, policy, nil,
		CommitComparison{Commit: deleted, Parent: clean, Violations: []Violation{{"protected/file", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: clean, Parent: base})
	f.check(bad, []string{bad}, policy, nil)
	f.check(base, nil, policy, nil, CommitComparison{Commit: base,
		Violations: []Violation{{"policy", pathpolicy.ReadOnly}, {"protected/file", pathpolicy.ReadOnly}}})
	// A name need not be representable as a line of text to be protected.
	odd := "protected/file\n\t\xff"
	bytesCommit := f.commit(map[string]string{"policy": "original", "protected/file": "original", "notes": "new", odd: "new"}, clean)
	f.check(bytesCommit, []string{clean}, policy, nil,
		CommitComparison{Commit: bytesCommit, Parent: clean, Violations: []Violation{{odd, pathpolicy.ReadOnly}}})
}

func TestMergeProtectionSelectsOneCompleteComparison(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"left", "right"}, Review: []string{"review"}}
	first := f.commit(map[string]string{"left": "old", "right": "old", "review": "old"})
	second := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "upstream"}, first)
	destination := []string{second}
	accepted := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "upstream", "notes": "new"}, first, second)
	mixed := f.commit(map[string]string{"left": "upstream", "right": "old", "review": "old"}, first, second)
	novel := f.commit(map[string]string{"left": "old", "right": "novel", "review": "old"}, first, second)
	samePolicy := f.commit(map[string]string{"left": "old", "right": "old", "review": "old", "notes": "parent"}, first)
	tied := f.commit(map[string]string{"left": "old", "right": "old", "review": "old", "notes": "new"}, first, samePolicy, second)
	f.check(accepted, destination, policy, nil, CommitComparison{Commit: accepted, Parent: second, merge: true})
	f.check(mixed, destination, policy, nil,
		CommitComparison{Commit: mixed, Parent: first, Violations: []Violation{{"left", pathpolicy.ReadOnly}}, merge: true})
	f.check(novel, destination, policy, nil,
		CommitComparison{Commit: novel, Parent: first, Violations: []Violation{{"right", pathpolicy.ReadOnly}}, merge: true})
	f.check(tied, []string{samePolicy, second}, policy, nil, CommitComparison{Commit: tied, Parent: first, merge: true})

	review := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "old"}, first, second)
	needsApproval := CommitComparison{Commit: review, Parent: second, Violations: []Violation{{"review", pathpolicy.Review}}, merge: true}
	f.check(review, destination, policy, nil, needsApproval)
	f.check(review, destination, policy, approvalIndex{"other-policy": {{review, second}: {}}}, needsApproval)
	f.check(review, destination, policy, approvalIndex{policy.Identity(): {{review, first}: {}}}, needsApproval)
	f.check(review, destination, policy, approvalIndex{policy.Identity(): {{review, second}: {}}},
		CommitComparison{Commit: review, Parent: second, merge: true, approved: true})

	third := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "old"}, second)
	octopus := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "old", "notes": "new"}, first, second, third)
	f.check(octopus, []string{third}, policy, nil, CommitComparison{Commit: octopus, Parent: third, merge: true})

	// A clean merge comparison cannot clear a finding from an earlier commit.
	untrusted := f.commit(map[string]string{"left": "local", "right": "old", "review": "old"}, first)
	requiresReview := f.commit(map[string]string{"left": "local", "right": "old", "review": "local"}, untrusted)
	merge := f.commit(map[string]string{"left": "upstream", "right": "upstream", "review": "upstream"}, requiresReview, second)
	f.check(merge, destination, policy, nil,
		CommitComparison{Commit: merge, Parent: second, merge: true},
		CommitComparison{Commit: untrusted, Parent: first, Violations: []Violation{{"left", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: requiresReview, Parent: untrusted, Violations: []Violation{{"review", pathpolicy.Review}}})
}

func TestHistoryProtectionRespectsWritableLanes(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{
		ReadOnly: []string{"src/locked", "src/locked/output/policy"},
		Writable: []string{"src", "src/locked/output"},
		Hidden:   []string{"src/hidden"},
	}
	base := f.commit(map[string]string{
		"src/locked/output/policy": "fixed",
		"src/locked/output/build":  "old",
		"outside":                  "old",
	})
	clean := f.commit(map[string]string{
		"src/locked/output/policy": "fixed",
		"src/locked/output/build":  "new",
		"outside":                  "old",
	}, base)
	bad := f.commit(map[string]string{
		"src/locked/output/policy": "changed",
		"src/locked/output/build":  "new",
		"src/hidden/new":           "hidden change",
		"outside":                  "changed",
	}, clean)
	f.check(clean, []string{base}, policy, nil, CommitComparison{Commit: clean, Parent: base})
	f.check(bad, []string{base}, policy, nil,
		CommitComparison{Commit: bad, Parent: clean,
			Violations: []Violation{{"outside", pathpolicy.ReadOnly}, {"src/hidden/new", pathpolicy.Hidden}, {"src/locked/output/policy", pathpolicy.ReadOnly}}},
		CommitComparison{Commit: clean, Parent: base})
}

func TestHistoryInspectionFailsClosed(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
	base := f.commit(map[string]string{"policy": "original"})
	bad := f.commit(map[string]string{"policy": "changed"}, base)
	missing := strings.Repeat("f", 40)
	for _, tip := range []string{"HEAD", "--all", missing} {
		if got, err := CheckHistory(context.Background(), f.git, f.repo, tip, []string{base}, policy, nil); err == nil || got != nil {
			t.Errorf("invalid or missing tip %q returned %v, %v", tip, got, err)
		}
	}
	if got, err := CheckHistory(context.Background(), f.git, f.repo, bad, []string{missing}, policy, nil); err == nil || got != nil {
		t.Errorf("missing destination returned %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := CheckHistory(ctx, f.git, f.repo, bad, []string{base}, policy, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled inspection returned %v", err)
	}
	// Git context inherited from a caller must not select another index,
	// object database or repository for the read-only checks.
	t.Setenv("GIT_DIR", "/nonexistent")
	t.Setenv("GIT_OBJECT_DIRECTORY", "/nonexistent")
	f.check(bad, []string{base}, policy, nil,
		CommitComparison{Commit: bad, Parent: base, Violations: []Violation{{"policy", pathpolicy.ReadOnly}}})
	// A shallow boundary could conceal a parent that must be checked.
	if err := os.WriteFile(filepath.Join(f.repo, "shallow"), []byte(bad+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := CheckHistory(context.Background(), f.git, f.repo, bad, []string{base}, policy, nil); err == nil || got != nil {
		t.Errorf("shallow history returned %v, %v", got, err)
	}
}

func TestMergeInspectionFailsAfterAcceptedParent(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
	first := f.commit(map[string]string{"policy": "original"})
	second := f.commit(map[string]string{"policy": "second"}, first)
	merge := f.commit(map[string]string{"policy": "original", "notes": "work"}, first, second)
	f.check(merge, []string{second}, policy, nil, CommitComparison{Commit: merge, Parent: first, merge: true})
	tree := f.run("", "rev-parse", second+"^{tree}")
	if err := os.Remove(filepath.Join(f.repo, "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	got, err := CheckHistory(context.Background(), f.git, f.repo, merge, []string{second}, policy, nil)
	if err == nil || got != nil {
		t.Errorf("incomplete later comparison returned %#v, %v", got, err)
	}
}

func TestSharedBranchComparisons(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"locked"}, Review: []string{"review"}}
	base := f.commit(nil)
	allowed := f.commit(map[string]string{"notes": "ok"}, base)
	review := f.commit(map[string]string{"review": "a"}, allowed)
	refused := f.commit(map[string]string{"locked": "b"}, allowed)
	merge := f.commit(map[string]string{"locked": "b", "review": "c"}, review, refused)
	budget := &inspectionBudget{outputLeft: 16 << 20}
	ctx := context.WithValue(t.Context(), checkInspectionKey{}, budget)
	check := newHistoryCheck(ctx, f.git, f.repo, policy, nil)
	first, err := check.check(merge, []string{base})
	if err != nil || len(first) != 4 || len(first.withOutcome(historyRefused)) != 1 || len(first.withOutcome(historyReviewRequired)) != 2 || first[0].Parent != refused {
		t.Fatalf("%+v %v", first, err)
	}
	first[0].Violations[0].Path = "edited"
	// Pay exactly for bare/shallow validation and this branch's own
	// revision list. No diff-tree output should be charged again.
	list := f.run(merge+"\n^"+refused+"\n", "rev-list", "--stdin", "--parents")
	budget.outputLeft = len("true\nfalse\n") + len(list) + 1
	second, err := check.check(merge, []string{refused})
	if err != nil || len(second) != 2 || second[0].Parent != refused || second[0].Violations[0].Path != "review" || second[1].Commit != review || budget.outputLeft != 0 {
		t.Fatalf("%+v %v, remaining %d", second, err, budget.outputLeft)
	}
	// An output failure while comparing a new commit must be retried.
	tip := f.commit(map[string]string{"locked": "edited"}, refused)
	budget.outputLeft = len("true\nfalse\n") + 82
	if _, err := check.check(tip, []string{refused}); !errors.Is(err, errInspectionOutput) {
		t.Fatal(err)
	}
	budget.outputLeft = 1024
	retry, err := check.check(tip, []string{refused})
	if err != nil || len(retry.withOutcome(historyRefused)) != 1 || budget.outputLeft != 1024-len("true\nfalse\n")-82-len("locked\x00") {
		t.Fatalf("%+v %v", retry, err)
	}
}
