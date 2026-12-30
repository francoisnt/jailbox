package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func reviewFrontendFixture(t *testing.T) (cli, calls, viewer string) {
	t.Helper()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "0")
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_PARAMETERS", "")
	t.Setenv("GIT_CONFIG_COUNT", "0")
	cmd := exec.Command("git", "init", "--quiet", "--template=")
	cmd.Env = displayEnv(true)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("initialize host Git: %v: %s", err, output)
	}

	safePath := []byte("protected\npath\x1b")
	const reviewedContent = "reviewed content\x1b[2J\r\u202e\n"
	p := reviewprotocol.Prepared{
		Branch:    []byte("target"),
		Candidate: "checked-candidate", Token: "retained-token", LaunchInputs: true,
		Commits: []reviewprotocol.Commit{
			{ID: "introduce", Parent: "base", Changes: []reviewprotocol.Change{{
				File:   reviewprotocol.File{Path: safePath, Status: "A"},
				Before: reviewprotocol.Object{Mode: "000000"}, After: reviewprotocol.Object{Mode: "100644", ID: "reviewed"},
				Review: true,
			}}},
			{ID: "revert", Parent: "introduce", Changes: []reviewprotocol.Change{
				{
					File:   reviewprotocol.File{Path: safePath, Status: "D"},
					Before: reviewprotocol.Object{Mode: "100644", ID: "reviewed"}, After: reviewprotocol.Object{Mode: "000000"},
					Review: true,
				}, {
					File:   reviewprotocol.File{Path: []byte("ordinary"), Status: "M"},
					Before: reviewprotocol.Object{Mode: "100644", ID: "before"}, After: reviewprotocol.Object{Mode: "120000", ID: "ordinary"},
				}, {
					File:   reviewprotocol.File{Path: []byte("asset\narchive"), Status: "M"},
					Before: reviewprotocol.Object{Mode: "100644", ID: "large-old"}, After: reviewprotocol.Object{Mode: "100644", ID: "large"},
				}, {
					File:   reviewprotocol.File{Path: []byte("other-asset"), Status: "A"},
					Before: reviewprotocol.Object{Mode: "000000"}, After: reviewprotocol.Object{Mode: "100644", ID: "large"},
				},
			}},
		},
		Files:        []reviewprotocol.File{{Path: []byte("ordinary"), Status: "touched"}, {Path: safePath, Status: "touched"}},
		Blobs:        map[string][]byte{"reviewed": []byte(reviewedContent), "before": []byte("old contents\n"), "ordinary": []byte("full-view content\n")},
		OmittedBlobs: map[string]int64{"large": 16777217, "large-old": 16777218},
	}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte, mode os.FileMode) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, data, mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv("REVIEW_TEST_DATA", write("prepared.json", data, 0600))
	calls = filepath.Join(root, "calls")
	t.Setenv("REVIEW_TEST_CALLS", calls)
	viewer = filepath.Join(root, "viewer")
	t.Setenv("REVIEW_TEST_VIEWED", viewer)
	t.Setenv("REVIEW_TEST_PATH", string(safePath))
	t.Setenv("REVIEW_TEST_OMITTED_PATH", "asset\narchive")
	t.Setenv("REVIEW_TEST_FORBIDDEN", filepath.Join(root, "forbidden"))
	t.Setenv("REVIEW_TEST_TOOL", write("viewer-tool", []byte(`#!/bin/sh
set -eu
test -d "$1" && test -d "$2"
printf 'invocation
' >> "$REVIEW_TEST_VIEWED"
for tree in "$1" "$2"; do
    for path in "$REVIEW_TEST_PATH" "$REVIEW_TEST_OMITTED_PATH" ordinary other-asset; do
        test ! -L "$tree/$path"
        if [ -f "$tree/$path" ]; then
            printf '<%s>
' "$path" >> "$REVIEW_TEST_VIEWED"
            cat "$tree/$path" >> "$REVIEW_TEST_VIEWED"
        fi
    done
done
`), 0700))
	cli = write("jailbox", []byte(`#!/bin/sh
printf '<%s> ' "$@" >> "$REVIEW_TEST_CALLS"
printf '\n' >> "$REVIEW_TEST_CALLS"
case "$1" in
review-prepare) cat "$REVIEW_TEST_DATA";;
review-apply) printf '%s\n' '{"result":"applied","message":"done"}';;
*) exit 1;;
esac
`), 0700)
	// Only the system and global settings outside the project are trusted.
	t.Setenv("GIT_CONFIG_SYSTEM", write("system-config", []byte("[diff]\ntool = fixture\n"), 0600))
	write("viewer-config", []byte(`[difftool "fixture"]
cmd = "$REVIEW_TEST_TOOL" "$LOCAL" "$REMOTE"
`), 0600)
	t.Setenv("GIT_CONFIG_GLOBAL", write("global-config", []byte("[include]\npath = viewer-config\n"), 0600))
	t.Setenv("GIT_EXTERNAL_DIFF", `touch "$REVIEW_TEST_FORBIDDEN"`)
	write("project/.gitattributes", []byte("* diff=forbidden\n"), 0600)
	write("project/.git/config", []byte(`[core]
repositoryformatversion = 0
[diff "forbidden"]
textconv = touch "$REVIEW_TEST_FORBIDDEN"
[difftool "fixture"]
cmd = touch "$REVIEW_TEST_FORBIDDEN"
`), 0600)

	return cli, calls, viewer
}

func TestReviewFrontendDisplaysSelectedDiffsAndDelegates(t *testing.T) {
	cli, calls, viewer := reviewFrontendFixture(t)
	var out, diagnostics bytes.Buffer
	if err := run(context.Background(), cli, "target", strings.NewReader("view-review\nview-all\napprove\n"), &out, &diagnostics); err != nil {
		t.Fatalf("review: %v, %s, %s", err, &out, &diagnostics)
	}
	output := out.String()
	terminal, _, found := strings.Cut(output, "(d) diff")
	if !found || !strings.Contains(terminal, "+reviewed content\\x1b[2J\\x0d\\u{202e}") ||
		!strings.Contains(terminal, "-reviewed content") || strings.Contains(terminal, "full-view content") ||
		strings.ContainsAny(terminal, "\x1b\r\u202e") ||
		!strings.Contains(output, "merge them into the host checkout and relaunch") ||
		!strings.Contains(output, "through git fetch jailbox, jailbox-check and direct pushes") ||
		!strings.Contains(output, "no usable review remote") || strings.Contains(output, "[y/N]") {
		t.Fatalf("incorrect terminal view or prompt: %s", output)
	}
	viewed, err := os.ReadFile(viewer)
	if err != nil || bytes.Count(viewed, []byte("invocation\n")) != 4 ||
		bytes.Count(viewed, []byte("<protected\npath\x1b>")) != 4 ||
		bytes.Count(viewed, []byte("reviewed content")) != 4 ||
		bytes.Count(viewed, []byte("full-view content")) != 1 ||
		bytes.Contains(viewed, []byte("<asset\narchive>")) || bytes.Contains(viewed, []byte("<other-asset>")) {
		t.Fatalf("viewer scopes: %q (%v), diagnostics: %s", viewed, err, &diagnostics)
	}
	trace, err := os.ReadFile(calls)
	if err != nil || string(trace) != "<review-prepare> <target> \n<review-apply> <target> <checked-candidate> <retained-token> \n" {
		t.Fatalf("public delegation: %q, %v", trace, err)
	}
	if _, err := os.Stat(os.Getenv("REVIEW_TEST_FORBIDDEN")); !os.IsNotExist(err) {
		t.Fatal("review ran a repository-local viewer, external diff or text conversion program")
	}

	prompts := strings.Split(output, "(a) approve or (r) reject [reject]")
	if len(prompts) != 4 {
		t.Fatalf("wanted three approval prompts: %s", output)
	}
	for _, screen := range prompts[:3] {
		at := strings.LastIndex(screen, "These file contents were not shown.")
		if at < 0 {
			t.Fatalf("approval prompt had no omission list: %s", screen)
		}
		omissions := screen[at:]
		if !strings.Contains(omissions, `"asset\narchive" in revert (16777218 bytes before, 16777217 bytes after)`) ||
			!strings.Contains(omissions, `"other-asset" in revert (16777217 bytes after)`) ||
			strings.Contains(omissions, "`git fetch jailbox`") {
			t.Fatalf("approval prompt did not describe omitted contents correctly: %s", screen)
		}
	}
	reviewViewer, _, _ := strings.Cut(prompts[1], "\nCommit introduce")
	if !strings.Contains(reviewViewer, `"asset\narchive" in revert (16777218 bytes before, 16777217 bytes after)`) {
		t.Fatalf("the review-required viewer did not report omitted contents: %s", reviewViewer)
	}
	fullViewer, _, _ := strings.Cut(prompts[2], "These file contents were not shown.")
	if !strings.Contains(fullViewer, "Contents were not shown (16777218 bytes before, 16777217 bytes after).") ||
		!strings.Contains(fullViewer, `A "other-asset"`) ||
		!strings.Contains(fullViewer, "Contents were not shown (16777217 bytes after).") {
		t.Fatalf("the full viewer did not report omitted contents: %s", fullViewer)
	}
}

func TestViewerRejectsUnsafeTreePaths(t *testing.T) {
	for _, path := range []string{"/absolute", "../escape", "dir/../escape", "foo/.git/config", ".GIT", "foo/.Git/config", "foo//bar", "foo\x00bar"} {
		if validViewerPath(path) {
			t.Errorf("viewer accepted path %q", path)
		}
	}
	if !validViewerPath("dir/named\nfile") {
		t.Fatal("viewer rejected a Git pathname containing a newline")
	}
}

func TestWithinProjectDetectsDirectoryAlias(t *testing.T) {
	project := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	if !withinProject(project, filepath.Join(alias, "child")) {
		t.Fatal("a pathname through a checkout alias was accepted as outside the project")
	}
}

func TestReviewViewerIgnoresRepositorySettings(t *testing.T) {
	cli, _, viewer := reviewFrontendFixture(t)

	// Capture every frontend Git working directory, including when TMPDIR
	// points inside the host checkout. The private Git commands must all
	// run outside it.
	project, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	t.Setenv("TMPDIR", project)
	trace := filepath.Join(bin, "git-cwds")
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("REVIEW_TEST_GIT", git)
	t.Setenv("REVIEW_TEST_GIT_TRACE", trace)
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(`#!/bin/sh
printf '%s\n' "$PWD" >> "$REVIEW_TEST_GIT_TRACE"
exec "$REVIEW_TEST_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GIT_DIR", filepath.Join(project, ".git"))
	t.Setenv("GIT_WORK_TREE", project)

	var diagnostics bytes.Buffer
	if err := run(context.Background(), cli, "target", strings.NewReader("view-review\nreject\n"), io.Discard, &diagnostics); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(viewer)
	if err != nil || bytes.Count(data, []byte("invocation\n")) != 2 {
		t.Fatalf("viewer did not use outside Git settings: %v, %q, %s", err, data, &diagnostics)
	}
	if _, err := os.Stat(os.Getenv("REVIEW_TEST_FORBIDDEN")); !os.IsNotExist(err) {
		t.Fatal("viewer loaded repository-local settings")
	}
	workingDirs, err := os.ReadFile(trace)
	if err != nil || len(workingDirs) == 0 {
		t.Fatalf("could not capture Git working directories: %v", err)
	}
	physicalProject, err := filepath.EvalSymlinks(project)
	if err != nil {
		t.Fatal(err)
	}
	for path := range strings.Lines(string(workingDirs)) {
		if withinProject(physicalProject, strings.TrimSuffix(path, "\n")) {
			t.Fatalf("frontend Git ran in the host checkout: %q", path)
		}
	}
}

func TestReviewViewerHonorsCallerGitSettings(t *testing.T) {
	cli, _, viewer := reviewFrontendFixture(t)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "difftool.fixture.cmd")
	t.Setenv("GIT_CONFIG_VALUE_0", `printf 'environment\n' >> "$REVIEW_TEST_VIEWED"; "$REVIEW_TEST_TOOL" "$LOCAL" "$REMOTE"`)
	if err := run(context.Background(), cli, "target", strings.NewReader("view-review\nreject\n"), io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(viewer)
	if err != nil || bytes.Count(data, []byte("environment\n")) != 2 {
		t.Fatalf("viewer did not use the caller Git settings: %v, %q", err, data)
	}
}

func TestReviewViewerRejectsConfigurationIncludedFromCheckout(t *testing.T) {
	cli, _, viewer := reviewFrontendFixture(t)
	if err := os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[include]\npath = project/.git/config\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var diagnostics bytes.Buffer
	if err := run(context.Background(), cli, "target", strings.NewReader("view-review\nreject\n"), io.Discard, &diagnostics); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostics.String(), "settings must come from outside the host checkout") {
		t.Fatalf("viewer did not report the checkout-sourced configuration: %s", &diagnostics)
	}
	for _, path := range []string{viewer, os.Getenv("REVIEW_TEST_FORBIDDEN")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("review ran a viewer despite the checkout-sourced configuration: %v", err)
		}
	}
}

func TestReviewFrontendUsesDefaultSandboxBranch(t *testing.T) {
	cli, calls, _ := reviewFrontendFixture(t)
	var out bytes.Buffer
	if err := run(t.Context(), cli, "", strings.NewReader("approve\n"), &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(calls)
	if err != nil || string(data) != "<review-prepare> \n<review-apply> <target> <checked-candidate> <retained-token> \n" {
		t.Fatalf("wrong default branch delegation: %q, %v", data, err)
	}
	if !strings.Contains(out.String(), `Sandbox branch "target"`) {
		t.Fatal(out.String())
	}
}

func TestReviewFrontendRejectsWithoutExplicitApproval(t *testing.T) {
	for name, answer := range map[string]string{
		"default": "\n", "reject": "reject\n", "eof": "approve", "viewer returned": "view-review\n",
	} {
		t.Run(name, func(t *testing.T) {
			cli, calls, _ := reviewFrontendFixture(t)
			if err := run(context.Background(), cli, "target", strings.NewReader(answer), io.Discard, io.Discard); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(calls)
			if err != nil || string(data) != "<review-prepare> <target> \n" {
				t.Fatalf("review performed an unapproved action: %q, %v", data, err)
			}
		})
	}
}

func TestReviewFrontendCancellationBeforeApproval(t *testing.T) {
	cli, calls, _ := reviewFrontendFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prompt := &cancelOnPrompt{cancel: cancel}
	if err := run(ctx, cli, "target", strings.NewReader("approve\n"), prompt, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("wanted cancellation: %v", err)
	}
	data, err := os.ReadFile(calls)
	if err != nil || strings.Contains(string(data), "review-apply") {
		t.Fatalf("cancellation applied a candidate: %q, %v", data, err)
	}
}

type cancelOnPrompt struct{ cancel context.CancelFunc }

func (w *cancelOnPrompt) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("(a) approve")) {
		w.cancel()
	}
	return len(p), nil
}

type reviewInput func() error

func (prepare reviewInput) Read(p []byte) (int, error) {
	if err := prepare(); err != nil {
		return 0, err
	}
	return copy(p, "approve\n"), io.EOF
}

func TestReviewCleanupWarning(t *testing.T) {
	for _, name := range []string{"approved", "apply failed"} {
		t.Run(name, func(t *testing.T) {
			cli, _, _ := reviewFrontendFixture(t)
			temp, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("TMPDIR", temp)
			backup := filepath.Join(t.TempDir(), "saved")
			fail := name == "apply failed"
			input := reviewInput(func() error {
				// Make lookup fail even for a privileged test user.
				if err := os.Rename(temp, backup); err != nil {
					return err
				}
				if err := os.Symlink(temp, temp); err != nil {
					return err
				}
				if fail {
					return os.Remove(cli)
				}
				return nil
			})
			var output, diagnostics bytes.Buffer
			err = run(t.Context(), cli, "target", input, &output, &diagnostics)
			if (err != nil) != fail || strings.Contains(output.String(), "Recorded approval") == fail {
				t.Fatalf("approval result changed: %v %s", err, &output)
			}
			if fail && !strings.Contains(err.Error(), "did not confirm") {
				t.Fatal(err)
			}
			dirs, err := filepath.Glob(filepath.Join(backup, "jailbox-review-*"))
			if err != nil || len(dirs) != 1 || !strings.Contains(diagnostics.String(), filepath.Join(temp, filepath.Base(dirs[0]))) || strings.Contains(diagnostics.String(), "reviewed content") {
				t.Fatal(dirs, err, diagnostics.String())
			}
		})
	}
}
