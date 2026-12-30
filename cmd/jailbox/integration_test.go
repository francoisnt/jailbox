package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

type integrationFixture struct {
	t                                        *testing.T
	project, source, base, candidate, latest string
}

func newIntegrationFixture(t *testing.T) integrationFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_COUNT": "0",
		"GIT_AUTHOR_NAME": "Fixture", "GIT_AUTHOR_EMAIL": "fixture@example.invalid",
		"GIT_COMMITTER_NAME": "Fixture", "GIT_COMMITTER_EMAIL": "fixture@example.invalid",
		"GIT_MERGE_AUTOEDIT": "no",
	} {
		t.Setenv(key, value)
	}
	f := integrationFixture{t: t, project: filepath.Join(root, "host project"), source: filepath.Join(root, "served repo")}
	f.git(root, "init", "-q", "--initial-branch=main", "--template=", f.project)
	f.write(f.project, "file", "base")
	f.git(f.project, "add", "file")
	f.git(f.project, "commit", "-qm", "base")
	f.base = f.git(f.project, "rev-parse", "HEAD")
	f.git(root, "clone", "-q", "--no-local", f.project, f.source)
	f.git(f.project, "remote", "add", "jailbox-linked", f.source)
	f.git(f.source, "switch", "-qc", "target")
	f.write(f.source, "file", "approved")
	f.git(f.source, "commit", "-qam", "approved")
	f.candidate = f.git(f.source, "rev-parse", "HEAD")
	f.git(f.source, "commit", "--allow-empty", "-qm", "newer tip")
	f.latest = f.git(f.source, "rev-parse", "HEAD")
	return f
}

func (f integrationFixture) git(dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.CommandContext(f.t.Context(), "git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSuffix(string(output), "\n")
}

func (f integrationFixture) write(dir, name, value string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
		f.t.Fatal(err)
	}
}

func (f integrationFixture) offer(answer string) (string, error) {
	f.t.Helper()
	var captured bytes.Buffer
	p := reviewprotocol.Prepared{Branch: []byte("target"), Remote: []byte("jailbox-linked"), Candidate: f.candidate}
	var diagnostics bytes.Buffer
	err := offerIntegration(f.t.Context(), f.project, p, func(prompt string) (string, error) {
		fmt.Fprint(&captured, prompt)
		return readAnswer(f.t.Context(), bufio.NewReader(strings.NewReader(answer)))
	}, &captured, &diagnostics)
	captured.Write(diagnostics.Bytes())
	if refs := f.git(f.project, "for-each-ref", "refs/jailbox/review-integration"); refs != "" {
		f.t.Fatalf("temporary integration refs remain: %s", refs)
	}
	return captured.String(), err
}

func (f integrationFixture) wrapGit(script string) {
	f.t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		f.t.Fatal(err)
	}
	bin := f.t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\n"+script+"\nexec \"$REVIEW_TEST_GIT\" \"$@\"\n"), 0700); err != nil {
		f.t.Fatal(err)
	}
	f.t.Setenv("REVIEW_TEST_GIT", git)
	f.t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestIntegrationUsesExactApprovedCommit(t *testing.T) {
	for _, name := range []string{"create", "fast-forward unchecked", "merge here"} {
		t.Run(name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			switch name {
			case "fast-forward unchecked":
				f.git(f.project, "branch", "target")
			case "merge here":
				f.git(f.project, "switch", "-qc", "target")
				f.write(f.project, "host-only", "host work")
				f.git(f.project, "add", "host-only")
				f.git(f.project, "commit", "-qm", "host work")
				hook := filepath.Join(f.project, ".git", "hooks", "post-merge")
				if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf 'host hook ran\\n'\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			output, err := f.offer("yes\n")
			if err != nil || !strings.Contains(output, `into host branch "target"? (y) yes or (n) no [y/N]`) || !strings.Contains(output, f.candidate) {
				t.Fatalf("integration: %v: %s", err, output)
			}
			if name == "merge here" {
				if got := f.git(f.project, "rev-parse", "target^2"); got != f.candidate || !strings.Contains(output, "host hook ran") {
					t.Fatalf("host Git did not merge the exact approved commit or show hook output: %s: %s", got, output)
				}
				return
			}
			want := f.candidate
			if name == "fast-forward unchecked" && strings.HasPrefix(f.git(f.project, "--version"), "git version 2.34.") {
				want = f.base
				if !strings.Contains(output, "requires Git 2.35") || !strings.Contains(output, "git switch -- 'target' && git merge") {
					t.Fatalf("Git 2.34 did not offer manual integration: %s", output)
				}
			}
			if got := f.git(f.project, "rev-parse", "target"); got != want {
				t.Fatalf("target = %s; want %s even though remote serves %s: %s", got, want, f.latest, output)
			}
		})
	}
}

func TestIntegrationFastForwardVersionCheck(t *testing.T) {
	for _, tc := range []struct {
		name, version string
		fastForward   bool
	}{
		{name: "old", version: "git version 2.34.99"},
		{name: "minimum", version: "git version 2.35.0", fastForward: true},
		{name: "unrecognized", version: "git version 2.35unknown"},
		{name: "could not run git version"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			f.git(f.project, "branch", "target")
			t.Setenv("REVIEW_TEST_VERSION", tc.version)
			f.wrapGit(`if [ "$1" = --version ]; then
    [ -n "$REVIEW_TEST_VERSION" ] || exit 1
    printf '%s\n' "$REVIEW_TEST_VERSION"
    exit 0
fi`)
			output, err := f.offer("y\n")
			want := f.candidate
			if !tc.fastForward {
				want = f.base
				if !strings.Contains(output, "requires Git 2.35") || !strings.Contains(output, "git switch -- 'target' && git merge") {
					t.Fatalf("expected manual integration: %s", output)
				}
			}
			if got := f.git(f.project, "rev-parse", "target"); err != nil || got != want {
				t.Fatalf("target = %s; want %s: %v: %s", got, want, err, output)
			}
		})
	}
}

func TestIntegrationRequiresFreshlyServedBranch(t *testing.T) {
	for _, name := range []string{"withheld", "unrelated tip"} {
		t.Run(name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			f.git(f.project, "fetch", "jailbox-linked")
			f.git(f.project, "cat-file", "-e", f.candidate)
			var want string
			if name == "withheld" {
				f.git(f.source, "switch", "-q", "main")
				f.git(f.source, "branch", "-D", "target")
				want = "did not deliver branch"
			} else {
				f.git(f.source, "reset", "-q", "--hard", f.base)
				want = "does not contain reviewed commit"
			}
			output, err := f.offer("y\n")
			if err != nil || strings.Contains(output, "Approval is recorded.") || !strings.Contains(output, want) ||
				!strings.Contains(output, "Run jailbox review again to retry") ||
				f.git(f.project, "branch", "--list", "target") != "" {
				t.Fatalf("integration used the old local objects: %v: %s", err, output)
			}
			if name == "withheld" && !strings.Contains(output, "couldn't find remote ref refs/heads/target") {
				t.Fatalf("expected fetch diagnostics: %s", output)
			}
		})
	}
}

func TestIntegrationPrintsCommandsWhenNoAutomaticUpdateRuns(t *testing.T) {
	for _, name := range []string{"declined", "other worktree", "needs merge"} {
		t.Run(name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			answer := "y\n"
			expected := "git branch -- 'target'"
			switch name {
			case "declined":
				answer = "\n"
			case "other worktree":
				path := filepath.Join(filepath.Dir(f.project), "linked 'checkout'")
				f.git(f.project, "worktree", "add", "-qb", "target", path)
				expected = "cd -- " + reviewprotocol.ShellQuote(path) + " && git merge"
			case "needs merge":
				f.git(f.project, "switch", "-qc", "target")
				f.git(f.project, "commit", "--allow-empty", "-qm", "host-only commit")
				f.git(f.project, "switch", "-q", "main")
				expected = "git switch -- 'target' && git merge"
			}
			before := f.git(f.project, "for-each-ref")
			output, err := f.offer(answer)
			if err != nil || !strings.Contains(output, expected) ||
				!strings.Contains(output, "cd -- "+reviewprotocol.ShellQuote(f.project)) ||
				!strings.Contains(output, "'jailbox-linked' 'refs/heads/target'") ||
				!strings.Contains(output, reviewprotocol.ShellQuote(f.candidate)) ||
				f.git(f.project, "for-each-ref") != before {
				t.Fatalf("expected commands and unchanged refs: %v: %s", err, output)
			}
		})
	}
}

func TestIntegrationRefusesSymbolicHostBranch(t *testing.T) {
	for _, referent := range []string{"main", "missing"} {
		t.Run(referent, func(t *testing.T) {
			f := newIntegrationFixture(t)
			f.git(f.project, "symbolic-ref", "refs/heads/target", "refs/heads/"+referent)
			before := f.git(f.project, "for-each-ref")
			output, err := f.offer("y\n")
			if err != nil || strings.Contains(output, "Approval is recorded.") || !strings.Contains(output, "symbolic reference") ||
				f.git(f.project, "for-each-ref") != before {
				t.Fatalf("integration did not reject a target pointing to a different branch: %v: %s", err, output)
			}
		})
	}
}

func TestIntegrationUsesReviewProjectDespiteInheritedGitContext(t *testing.T) {
	f := newIntegrationFixture(t)
	foreign := filepath.Join(filepath.Dir(f.project), "foreign repo")
	f.git(f.project, "clone", "-q", "--no-local", f.project, foreign)
	f.git(foreign, "remote", "add", "jailbox-linked", f.source)
	before := f.git(foreign, "for-each-ref")
	t.Run("offer with an inherited repository and index", func(t *testing.T) {
		t.Setenv("GIT_DIR", filepath.Join(foreign, ".git"))
		t.Setenv("GIT_INDEX_FILE", filepath.Join(foreign, ".git", "index"))
		output, err := f.offer("y\n")
		if err != nil {
			t.Fatalf("integration: %v: %s", err, output)
		}
	})
	if f.git(f.project, "branch", "--list", "target") == "" || f.git(f.project, "rev-parse", "target") != f.candidate {
		t.Fatal("integration did not create the branch in the reviewed project")
	}
	if f.git(foreign, "for-each-ref") != before {
		t.Fatal("integration changed refs in another repository")
	}
}

func TestIntegrationReportsGitConflict(t *testing.T) {
	for _, name := range []string{"merge commit", "squash"} {
		t.Run(name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			f.git(f.project, "switch", "-qc", "target")
			f.write(f.project, "file", "different host change")
			f.git(f.project, "commit", "-qam", "diverged")
			if name == "squash" {
				f.git(f.project, "config", "branch.target.mergeOptions", "--squash")
			}
			before := f.git(f.project, "rev-parse", "target")
			output, err := f.offer("y\n")
			if err != nil || !strings.Contains(output, "CONFLICT") ||
				!strings.Contains(output, "Resolve the merge conflicts, stage the fixes, and run git commit") ||
				f.git(f.project, "rev-parse", "target") != before || f.git(f.project, "ls-files", "--unmerged") == "" {
				t.Fatalf("Git's ordinary conflict workflow was lost: %v: %s", err, output)
			}
			if name == "merge commit" && f.git(f.project, "rev-parse", "MERGE_HEAD") != f.candidate {
				t.Fatal("Git did not leave the exact approved commit in MERGE_HEAD")
			}
		})
	}
}

func TestIntegrationReportsHookRefusal(t *testing.T) {
	f := newIntegrationFixture(t)
	f.git(f.project, "switch", "-qc", "target")
	f.write(f.project, "host-only", "host work")
	f.git(f.project, "add", "host-only")
	f.git(f.project, "commit", "-qm", "host work")
	before := f.git(f.project, "rev-parse", "target")
	hook := filepath.Join(f.project, ".git", "hooks", "pre-merge-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nprintf 'host hook refused\\n' >&2\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	output, err := f.offer("y\n")
	if err != nil || !strings.Contains(output, "host hook refused") ||
		!strings.Contains(output, "Integration stopped because git merge failed") ||
		!strings.Contains(output, "Run jailbox review again to retry") ||
		f.git(f.project, "rev-parse", "target") != before {
		t.Fatalf("approval or hook refusal was reported incorrectly: %v: %s", err, output)
	}
}

func TestIntegrationReportsBranchUpdateFailure(t *testing.T) {
	for _, exists := range []bool{false, true} {
		name := "create"
		if exists {
			name = "fast-forward"
		}
		t.Run(name, func(t *testing.T) {
			f := newIntegrationFixture(t)
			want := "could not be created"
			if exists {
				f.git(f.project, "branch", "target")
				// Exercise a failed local fetch even in the minimum-Git CI job.
				f.wrapGit(`if [ "$1" = --version ]; then
    printf 'git version 2.35.0\n'
    exit 0
fi`)
				want = "the fast-forward of host branch"
			}
			f.write(f.project, ".git/refs/heads/target.lock", "")
			before := f.git(f.project, "for-each-ref", "refs/heads/target")
			output, err := f.offer("y\n")
			if err != nil || strings.Contains(output, "Approval is recorded.") || !strings.Contains(output, want) ||
				!strings.Contains(output, "target.lock") || !strings.Contains(output, "Run jailbox review again to retry") ||
				f.git(f.project, "for-each-ref", "refs/heads/target") != before {
				t.Fatalf("approval or branch update failure was reported incorrectly: %v: %s", err, output)
			}
		})
	}
}

func (f integrationFixture) reviewCLI(required bool) string {
	t, fixture := f.t, filepath.Dir(f.project)
	p := reviewprotocol.Prepared{
		Branch: []byte("target"), Remote: []byte("jailbox-linked"), Candidate: f.candidate, Token: "prepared-token",
	}
	p.Commits = []reviewprotocol.Commit{{ID: f.candidate, Parent: f.base, Changes: []reviewprotocol.Change{{
		File:   reviewprotocol.File{Path: []byte("file"), Status: "M"},
		Before: reviewprotocol.Object{Mode: "100644", ID: "before"}, After: reviewprotocol.Object{Mode: "100644", ID: "after"}, Review: required,
	}}}}
	p.Blobs = map[string][]byte{"before": []byte("base"), "after": []byte("approved")}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	f.write(fixture, "prepared.json", string(data))
	t.Setenv("REVIEW_TEST_PREPARED", filepath.Join(fixture, "prepared.json"))
	cli := filepath.Join(fixture, "review-cli")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
case "$1" in
    review-prepare) cat "$REVIEW_TEST_PREPARED";;
    review-apply) printf '%s\n' '{"result":"applied"}';;
    *) exit 1;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}

	return cli
}

func TestReviewSurvivesIntegrationFailure(t *testing.T) {
	for _, required := range []bool{false, true} {
		for _, failure := range []string{"fetch", "conflict"} {
			t.Run(fmt.Sprintf("%s/review=%t", failure, required), func(t *testing.T) {
				f := newIntegrationFixture(t)
				t.Chdir(f.project)
				want := "Integration stopped"
				if failure == "fetch" {
					f.git(f.project, "remote", "remove", "jailbox-linked")
				} else {
					f.git(f.project, "switch", "-qc", "target")
					f.write(f.project, "file", "host edit")
					f.git(f.project, "commit", "-qam", "diverged")
					want = "Resolve the merge conflicts"
				}
				answer := "y\n"
				if required {
					answer = "a\n" + answer
				}
				var out, diag bytes.Buffer
				err := run(t.Context(), f.reviewCLI(required), "target", strings.NewReader(answer), &out, &diag)
				if err != nil || !strings.Contains(out.String(), want) || strings.Contains(out.String(), "Recorded approval") != required {
					t.Fatalf("review result: %v: %s %s", err, &out, &diag)
				}
			})
		}
	}
}

func TestReviewStreamsMergeEditorOutput(t *testing.T) {
	f := newIntegrationFixture(t)
	t.Chdir(f.project)
	f.git(f.project, "switch", "-qc", "target")
	f.write(f.project, "host-only", "host work")
	f.git(f.project, "add", "host-only")
	f.git(f.project, "commit", "-qm", "host work")
	fixture := filepath.Dir(f.project)
	editor := filepath.Join(fixture, "merge-editor")
	t.Setenv("GIT_MERGE_AUTOEDIT", "yes")
	t.Setenv("GIT_EDITOR", reviewprotocol.ShellQuote(editor))
	if err := os.WriteFile(editor, []byte(`#!/bin/sh
printf 'merge editor prompt\n'
i=0
while [ ! -f "$REVIEW_TEST_PROMPT_SEEN" ]; do
    [ "$i" -lt 40 ] || exit 1
    i=$((i+1))
    sleep 0.05
done
printf 'merge editor finished\n'
`), 0700); err != nil {
		t.Fatal(err)
	}
	cli := f.reviewCLI(false)
	marker := filepath.Join(fixture, "prompt-seen")
	t.Setenv("REVIEW_TEST_PROMPT_SEEN", marker)
	out := &mergeEditorOutput{marker: marker}
	var diagnostics bytes.Buffer
	if err := run(t.Context(), cli, "target", strings.NewReader("y\n"), out, &diagnostics); err != nil {
		t.Fatalf("review: %v: %s: %s", err, out.captured.String(), diagnostics.String())
	}
	if !strings.Contains(out.captured.String(), "merge editor finished") {
		t.Fatalf("the merge editor waited for buffered output: %s: %s", out.captured.String(), diagnostics.String())
	}
}

type mergeEditorOutput struct {
	captured bytes.Buffer
	marker   string
}

func (out *mergeEditorOutput) Write(data []byte) (int, error) {
	n, err := out.captured.Write(data)
	if err == nil && bytes.Contains(out.captured.Bytes(), []byte("merge editor prompt")) {
		err = os.WriteFile(out.marker, nil, 0600)
	}
	return n, err
}

func TestIntegrationShellQuoting(t *testing.T) {
	value := "line\n'$(exit 5)\xff"
	arg := reviewprotocol.ShellQuote(value)
	cmd := exec.CommandContext(t.Context(), "bash", "-c", "printf '%s' "+arg)
	cmd.Stderr = io.Discard
	out, err := cmd.Output()
	if err != nil || string(out) != value || strings.ContainsRune(arg, '\n') {
		t.Fatalf("shell argument %s decoded as %q: %v", arg, out, err)
	}
}
