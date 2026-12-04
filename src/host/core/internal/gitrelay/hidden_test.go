package gitrelay

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
)

// Hidden inspection intentionally honors effective user ignore sources.
// Keep the fixtures independent of the developer's own configuration.
func newHiddenFixture(t *testing.T) cloneFixture {
	t.Helper()
	f := newCloneFixture(t)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(f.root, "xdg"))
	return f
}

func TestHiddenEmptyPathsNoOp(t *testing.T) {
	// Neither the project nor the Git executable has to be usable when
	// there are no hidden paths to inspect.
	if err := ValidateHiddenPaths(context.Background(), "/nonexistent-git", "/nonexistent-project", "", nil); err != nil {
		t.Fatal(err)
	}
}

func TestHiddenNonGitNoOp(t *testing.T) {
	project := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	ctx := context.Background()
	for _, git := range []string{"", "/nonexistent-git"} {
		if err := ValidateHiddenPaths(ctx, git, project, "", []string{"private"}); err != nil {
			t.Fatalf("non-Git project required Git (%q): %v", git, err)
		}
	}
	// Clone creation has already selected a Git commit, so a disappearing
	// checkout cannot be mistaken for a normal non-Git project.
	if err := ValidateHiddenPaths(ctx, "", project, strings.Repeat("a", 40), []string{"private"}); err == nil {
		t.Fatal("selected commit accepted without a checkout")
	}
}

func TestHiddenGitSelection(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	f.write(f.project, ".gitignore", "private\n")
	paths := []string{"private"}
	if err := ValidateHiddenPaths(ctx, "", f.project, "", paths); err != nil {
		t.Fatalf("host Git discovery: %v", err)
	}
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", paths); err != nil {
		t.Fatalf("explicit Git executable: %v", err)
	}
	if err := ValidateHiddenPaths(ctx, filepath.Join(f.root, "missing-git"), f.project, "", paths); err == nil {
		t.Fatal("invalid explicit executable accepted instead of refusing")
	}
	t.Setenv("PATH", t.TempDir())
	if err := ValidateHiddenPaths(ctx, "", f.project, "", paths); err == nil {
		t.Fatal("Git checkout accepted without a Git executable")
	}
}

func TestHiddenHostValidation(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	f.write(f.project, ".gitignore", "private\nignored-dir/\n\\[literal\\]\n")
	f.write(f.project, "private", "untracked")
	f.write(f.project, "[literal]", "untracked")
	if err := os.MkdirAll(filepath.Join(f.project, ".git/info"), 0755); err != nil {
		t.Fatal(err)
	}
	f.write(f.project, ".git/info/exclude", "local-secret\n")
	if err := os.Mkdir(filepath.Join(f.project, "ignored-dir"), 0755); err != nil {
		t.Fatal(err)
	}
	validate := func(project string, paths ...string) error {
		return ValidateHiddenPaths(ctx, f.git, project, "", paths)
	}
	if err := validate(f.project, "private", "ignored-dir", "[literal]", "local-secret"); err != nil {
		t.Fatal(err)
	}
	if err := validate(f.project, "private", "not-ignored"); err == nil || !strings.Contains(err.Error(), "not ignored") || strings.Contains(err.Error(), "private") {
		t.Fatalf("unignored pathname diagnostic: %v", err)
	}
	f.run(f.project, "add", "-f", "private")
	if err := validate(f.project, "private"); err == nil || !strings.Contains(err.Error(), "index") {
		t.Fatalf("staged hidden file: %v", err)
	}
	f.commit(f.project)
	f.run(f.project, "rm", "--cached", "private")
	if err := validate(f.project, "PRIVATE"); err == nil || !strings.Contains(err.Error(), "committed tree") {
		t.Fatalf("case-equivalent committed hidden file: %v", err)
	}
	f.write(f.project, ".gitignore", "")
	if err := validate(f.project, "[literal]"); err == nil || !strings.Contains(err.Error(), "not ignored") {
		t.Fatalf("changed ignore rules: %v", err)
	}
	// Enclosing checkout projects use paths relative to the actual Git root.
	sub := filepath.Join(f.project, "sub")
	if err := os.Mkdir(sub, 0755); err != nil {
		t.Fatal(err)
	}
	f.write(sub, ".gitignore", "private\n")
	if err := validate(sub, "private"); err != nil {
		t.Fatal(err)
	}
}

func TestHiddenDirectoryOnlyIgnore(t *testing.T) {
	f := newHiddenFixture(t)
	f.write(f.project, ".gitignore", "secrets/\n")
	validate := func() error {
		return ValidateHiddenPaths(context.Background(), f.git, f.project, "", []string{"secrets"})
	}
	if err := validate(); err != nil {
		t.Fatalf("absent directory reservation: %v", err)
	}
	f.write(f.project, "secrets", "ordinary file")
	if err := validate(); err == nil || !strings.Contains(err.Error(), "not ignored") {
		t.Fatalf("directory-only pattern accepted an existing file: %v", err)
	}
	if err := os.Remove(filepath.Join(f.project, "secrets")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(f.project, "secrets"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := validate(); err != nil {
		t.Fatalf("existing ignored directory: %v", err)
	}
}

func TestHiddenCloneValidationOnlyOnCreation(t *testing.T) {
	f := newHiddenFixture(t)
	state := testStateLayout(t, f.root)
	checkout := f.checkout(f.project)
	ctx := context.Background()
	f.write(f.project, ".gitignore", "")
	if created, err := state.PrepareClone(ctx, f.git, checkout, nil, "private"); err == nil || created {
		t.Fatalf("unignored hidden path during clone creation: %t, %v", created, err)
	}
	expectMissing(t, state.ClonePath())
	f.write(f.project, ".gitignore", "private\n")
	if created, err := state.PrepareClone(ctx, f.git, checkout, nil, "private"); err != nil || !created {
		t.Fatalf("initial checked clone: %t, %v", created, err)
	}
	// The launch preflight remains responsible for the host's current
	// ignore policy; clone preparation must not repeat it on reuse.
	f.write(f.project, ".gitignore", "")
	f.write(state.ClonePath(), "tracked", "retained work")
	if created, err := state.PrepareClone(ctx, "/nonexistent-git", checkout, nil, "private"); err != nil || created {
		t.Fatalf("retained clone preparation: %t, %v", created, err)
	}
	f.expectFile(state.ClonePath(), "tracked", "retained work")
}

func TestHiddenUnbornAndLinkedWorktree(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	linked := filepath.Join(f.root, "linked")
	f.run(f.project, "worktree", "add", "-b", "linked", linked)
	f.write(linked, ".gitignore", "secret\n")
	if err := ValidateHiddenPaths(ctx, f.git, linked, "", []string{"secret"}); err != nil {
		t.Fatal(err)
	}
	unborn := filepath.Join(f.root, "unborn")
	if err := os.Mkdir(unborn, 0755); err != nil {
		t.Fatal(err)
	}
	f.run(unborn, "init", "--initial-branch=main")
	f.write(unborn, ".gitignore", "secret\n")
	if err := ValidateHiddenPaths(ctx, f.git, unborn, "", []string{"secret"}); err != nil {
		t.Fatal(err)
	}
}

func TestHiddenTrackingRecordComparison(t *testing.T) {
	for _, tc := range []struct{ record, hidden string }{
		{"100644 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0\tCafé/file\x00", "CAFE\u0301"},
		{"160000 aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa 0\tmodule\x00", "MODULE/private"},
	} {
		key, ok := pathpolicy.CanonicalPath(tc.hidden)
		if !ok {
			t.Fatalf("invalid test key: %q", tc.hidden)
		}
		if err := checkHiddenEntries([]byte(tc.record), "index", []hiddenPath{{tc.hidden, key}}); err == nil {
			t.Fatalf("tracked entry not detected: %q", tc.record)
		}
	}
}

func TestHiddenUnverifiableCanonicalPaths(t *testing.T) {
	f := newHiddenFixture(t)
	acute := strings.Repeat("\u0301", 30)
	names := []string{"a" + acute + "\u0323", "a\u0323" + acute}
	for _, name := range names {
		if err := ValidateHiddenPaths(context.Background(), f.git, f.project, "", []string{name}); err == nil || !strings.Contains(err.Error(), "Unicode comparison") {
			t.Fatalf("unverifiable hidden declaration: %v", err)
		}
		for _, source := range []string{"index", "committed tree"} {
			id := strings.Repeat("a", 40)
			header := "100644 " + id + " 0"
			if source == "committed tree" {
				header = "100644 blob " + id
			}
			record := header + "\t" + name + "\x00"
			if err := checkHiddenEntries([]byte(record), source, []hiddenPath{{"private", "private"}}); err == nil || !strings.Contains(err.Error(), "Unicode comparison") {
				t.Fatalf("unverifiable %s entry: %v", source, err)
			}
		}
	}
}

func TestHiddenUnreadableIgnore(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read files regardless of mode")
	}
	f := newHiddenFixture(t)
	ctx := context.Background()
	f.write(f.project, "private", "fixture")
	f.write(f.project, ".gitignore", "!private\n")
	if err := os.MkdirAll(filepath.Join(f.project, ".git/info"), 0755); err != nil {
		t.Fatal(err)
	}
	f.write(f.project, ".git/info/exclude", "private\n")
	if err := os.Chmod(filepath.Join(f.project, ".gitignore"), 0000); err != nil {
		t.Fatal(err)
	}
	// Native Git can report success based on the remaining sources, while
	// warning that it could not read the higher-priority ignore file.
	output, err := gitCommand(ctx, f.git, f.project, "", "check-ignore", "--no-index", "--quiet", "--", "./private").CombinedOutput()
	if err != nil || len(output) == 0 {
		t.Fatalf("fixture must produce a successful Git check with a diagnostic: %v, %q", err, output)
	}
	err = ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"private"})
	if err == nil || !strings.Contains(err.Error(), "Git reported a diagnostic") || !strings.Contains(err.Error(), `"private"`) {
		t.Fatalf("incomplete ignore policy was accepted or not diagnosed: %v", err)
	}
}

func TestHiddenSparseIndexAndLayout(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	for _, dir := range []string{"outside", "inside"} {
		if err := os.Mkdir(filepath.Join(f.project, dir), 0755); err != nil {
			t.Fatal(err)
		}
		f.write(f.project, dir+"/file", "tracked")
	}
	f.run(f.project, "add", "outside", "inside")
	f.commit(f.project)
	f.run(f.project, "sparse-checkout", "set", "--sparse-index", "inside")
	expectMissing(t, filepath.Join(f.project, "outside"))
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"outside"}); err == nil || !strings.Contains(err.Error(), "index") {
		t.Fatalf("sparse index hid tracked entry: %v", err)
	}
	f.run(f.project, "sparse-checkout", "disable")
	f.write(f.project, ".gitignore", "secret\n")
	index := filepath.Join(f.project, ".git/index")
	before, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"secret"}); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(index)
	if err != nil || string(after) != string(before) {
		t.Fatal("hidden validation changed index")
	}
	f.run(f.project, "config", "core.worktree", f.root)
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"secret"}); err == nil {
		t.Fatal("inconsistent worktree location accepted")
	}
}

func TestHiddenSelectedCommit(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	f.write(f.project, ".gitignore", "private\n")
	selected := f.checkout(f.project)
	if err := ValidateHiddenPaths(ctx, f.git, f.project, selected.Commit, []string{"private"}); err != nil {
		t.Fatal(err)
	}
	f.write(f.project, "private", "new commit")
	f.run(f.project, "add", "-f", "private")
	f.commit(f.project)
	destination := filepath.Join(f.root, "clone")
	if err := CreateClone(ctx, f.git, selected, destination, nil); err == nil {
		t.Fatal("clone creation accepted a different commit from hidden validation")
	}
	expectMissing(t, destination)

	// If the host moves on to an untracked version, clone preparation must
	// still check the selected commit, not the new HEAD.
	selected = f.checkout(f.project)
	f.run(f.project, "rm", "private")
	f.commit(f.project)
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"private"}); err != nil {
		t.Fatalf("current checkout should pass: %v", err)
	}
	state := testStateLayout(t, f.root)
	if created, err := state.PrepareClone(ctx, f.git, selected, nil, "private"); err == nil || created || !strings.Contains(err.Error(), "committed tree") {
		t.Fatalf("selected commit hidden-path validation: %t, %v", created, err)
	}
	expectMissing(t, state.ClonePath())
}

func TestHiddenIgnoreSourceAndReadOnlyInspection(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	home := filepath.Join(f.root, "home")
	xdg := filepath.Join(home, ".config")
	if err := os.MkdirAll(filepath.Join(xdg, "git"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", xdg)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	f.write(xdg, "git/ignore", "user-ignored\n")
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"user-ignored"}); err != nil {
		t.Fatal(err)
	}
	// The system configuration may choose an ignore file as well.
	systemIgnore := filepath.Join(f.root, "system-ignore")
	systemConfig := filepath.Join(f.root, "system-config")
	f.write(f.root, "system-ignore", "system-ignored\n")
	f.write(f.root, "system-config", "[core]\nexcludesFile = "+systemIgnore+"\n")
	t.Setenv("GIT_CONFIG_SYSTEM", systemConfig)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"system-ignored"}); err != nil {
		t.Fatal(err)
	}
	// A real global configuration file can override the system source.
	globalIgnore := filepath.Join(f.root, "global-ignore")
	globalConfig := filepath.Join(f.root, "global-config")
	f.write(f.root, "global-ignore", "global-ignored\n")
	f.write(f.root, "global-config", "[core]\nexcludesFile = "+globalIgnore+"\n")
	t.Setenv("GIT_CONFIG_GLOBAL", globalConfig)
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"global-ignored"}); err != nil {
		t.Fatal(err)
	}
	f.write(f.root, "repository-ignore", "repo-ignored\n")
	f.run(f.project, "config", "core.excludesFile", filepath.Join(f.root, "repository-ignore"))
	// A harmless monitor records any invocation. These index queries must
	// never run it, even if ordinary Git commands would.
	monitor := filepath.Join(f.root, "monitor")
	marker := filepath.Join(f.root, "monitor-called")
	t.Setenv("HIDDEN_TEST_MARKER", marker)
	if err := os.WriteFile(monitor, []byte("#!/bin/sh\ntouch \"$HIDDEN_TEST_MARKER\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	f.run(f.project, "config", "core.fsmonitor", monitor)
	hooks := filepath.Join(f.root, "hooks")
	if err := os.Mkdir(hooks, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(monitor, filepath.Join(hooks, "post-index-change")); err != nil {
		t.Fatal(err)
	}
	f.run(f.project, "config", "core.hooksPath", hooks)
	f.run(f.project, "config", "diff.external", monitor)
	index := filepath.Join(f.project, ".git/index")
	config := filepath.Join(f.project, ".git/config")
	beforeIndex, err := os.ReadFile(index)
	if err != nil {
		t.Fatal(err)
	}
	beforeConfig, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"repo-ignored"}); err != nil {
		t.Fatal(err)
	}
	afterIndex, err := os.ReadFile(index)
	if err != nil || string(beforeIndex) != string(afterIndex) {
		t.Fatal("index changed")
	}
	afterConfig, err := os.ReadFile(config)
	if err != nil || string(beforeConfig) != string(afterConfig) {
		t.Fatal("config changed")
	}
	expectMissing(t, marker)
}

func TestHiddenTrackedSubmodule(t *testing.T) {
	f := newHiddenFixture(t)
	ctx := context.Background()
	commit := f.checkout(f.project).Commit
	f.run(f.project, "update-index", "--add", "--cacheinfo", "160000,"+commit+",module")
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"module/private"}); err == nil || !strings.Contains(err.Error(), "index") {
		t.Fatalf("submodule in index: %v", err)
	}
	f.commit(f.project)
	f.run(f.project, "update-index", "--force-remove", "module")
	if err := ValidateHiddenPaths(ctx, f.git, f.project, "", []string{"module/private"}); err == nil || !strings.Contains(err.Error(), "committed tree") {
		t.Fatalf("submodule in committed tree: %v", err)
	}
}
