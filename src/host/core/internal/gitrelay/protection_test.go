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

	"github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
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

func (f historyFixture) check(tip string, destination []string, policy pathpolicy.PathPolicy, want ...Violation) {
	f.t.Helper()
	got, err := CheckHistory(context.Background(), f.git, f.repo, tip, destination, policy)
	if err != nil {
		f.t.Fatal(err)
	}
	compare := func(a, b Violation) int {
		if a.Commit != b.Commit {
			return strings.Compare(a.Commit, b.Commit)
		}
		return strings.Compare(a.Path, b.Path)
	}
	slices.SortFunc(got, compare)
	slices.SortFunc(want, compare)
	if !reflect.DeepEqual(got, want) {
		f.t.Errorf("violations = %#v, want %#v", got, want)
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
	f.check(clean, []string{base}, policy)
	f.check(bad, []string{base}, policy, Violation{bad, "policy", pathpolicy.ReadOnly})
	f.check(reverted, []string{base}, policy, Violation{bad, "policy", pathpolicy.ReadOnly}, Violation{reverted, "policy", pathpolicy.ReadOnly})
	f.check(deleted, []string{base}, policy, Violation{deleted, "protected/file", pathpolicy.ReadOnly})
	f.check(bad, []string{bad}, policy)
	f.check(base, nil, policy, Violation{base, "policy", pathpolicy.ReadOnly}, Violation{base, "protected/file", pathpolicy.ReadOnly})
	// A name need not be representable as a line of text to be protected.
	odd := "protected/file\n\t\xff"
	bytesCommit := f.commit(map[string]string{"policy": "original", "protected/file": "original", "notes": "new", odd: "new"}, clean)
	f.check(bytesCommit, []string{clean}, policy, Violation{bytesCommit, odd, pathpolicy.ReadOnly})
}

func TestMergeProtectionChecksEveryParent(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
	base := f.commit(map[string]string{"policy": "old"})
	other := f.commit(map[string]string{"policy": "different"}, base)
	first := f.commit(map[string]string{"policy": "old", "notes": "first"}, base)
	// The merge leaves the first parent's policy unchanged but differs from
	// the second parent's policy. Both parent histories are already accepted.
	merge := f.commit(map[string]string{"policy": "old", "notes": "first"}, first, other)
	f.check(merge, []string{first, other}, policy, Violation{merge, "policy", pathpolicy.ReadOnly})
	both := f.commit(map[string]string{"policy": "third"}, first, other)
	f.check(both, []string{first, other}, policy, Violation{both, "policy", pathpolicy.ReadOnly})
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
	f.check(clean, []string{base}, policy)
	f.check(bad, []string{base}, policy,
		Violation{bad, "outside", pathpolicy.ReadOnly}, Violation{bad, "src/hidden/new", pathpolicy.Hidden}, Violation{bad, "src/locked/output/policy", pathpolicy.ReadOnly})
}

func TestHistoryInspectionFailsClosed(t *testing.T) {
	f := newHistoryFixture(t)
	policy := pathpolicy.PathPolicy{RootWritable: true, ReadOnly: []string{"policy"}}
	base := f.commit(map[string]string{"policy": "original"})
	bad := f.commit(map[string]string{"policy": "changed"}, base)
	missing := strings.Repeat("f", 40)
	for _, tip := range []string{"HEAD", "--all", missing} {
		if got, err := CheckHistory(context.Background(), f.git, f.repo, tip, []string{base}, policy); err == nil || got != nil {
			t.Errorf("invalid or missing tip %q returned %v, %v", tip, got, err)
		}
	}
	if got, err := CheckHistory(context.Background(), f.git, f.repo, bad, []string{missing}, policy); err == nil || got != nil {
		t.Errorf("missing destination returned %v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := CheckHistory(ctx, f.git, f.repo, bad, []string{base}, policy); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled inspection returned %v", err)
	}
	// Git context inherited from a caller must not select another index,
	// object database or repository for the read-only checks.
	t.Setenv("GIT_DIR", "/nonexistent")
	t.Setenv("GIT_OBJECT_DIRECTORY", "/nonexistent")
	f.check(bad, []string{base}, policy, Violation{bad, "policy", pathpolicy.ReadOnly})
	// A shallow boundary could conceal a parent that must be checked.
	if err := os.WriteFile(filepath.Join(f.repo, "shallow"), []byte(bad+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := CheckHistory(context.Background(), f.git, f.repo, bad, []string{base}, policy); err == nil || got != nil {
		t.Errorf("shallow history returned %v, %v", got, err)
	}
}
