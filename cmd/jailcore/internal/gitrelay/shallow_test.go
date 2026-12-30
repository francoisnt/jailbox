package gitrelay

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestShallowLaunch(t *testing.T) {
	f := newCloneFixture(t)
	state := testStateLayout(t, f.root)
	f.write(f.project, ".git/shallow", f.run(f.project, "rev-parse", "HEAD")+"\n")
	prepare := func() error { return PrepareSandboxClone(t.Context(), state.root, f.git, f.project, io.Discard) }
	if err := prepare(); err == nil || !strings.Contains(err.Error(), "git fetch --unshallow REMOTE") {
		t.Fatal(err)
	}
	expectMissing(t, state.ClonePath())
	expectMissing(t, testCachePath(t, state, IncomingCache, ""))
	f.run(f.root, "clone", "--no-local", "--depth=1", f.project, state.ClonePath())
	if err := prepare(); err != nil {
		t.Fatal(err)
	}
	if f.run(state.ClonePath(), "rev-parse", "--is-shallow-repository") != "true" {
		t.Fatal("retained clone replaced")
	}
}

func TestShallowExtraRefs(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	r.advance(r.fork, "main", "missing")
	tip := r.advance(r.fork, "main", "cut")
	r.run(r.fork, "tag", "cut")
	r.run(r.project, "fetch", "--depth=1", "--tags", "fork")
	if err := os.RemoveAll(r.state.root); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(r.state.root, 0700); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, &out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"refs/tags/cut", "refs/remotes/fork/main", "git fetch --tags REMOTE", "git fetch REMOTE", "new sandbox clone"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(out.String())
		}
	}
	if strings.Contains(out.String(), "then retry") {
		t.Fatal(out.String())
	}
	// Completing the host alone leaves the published clone unchanged.
	r.run(r.project, "fetch", "--unshallow", "fork")
	if err := PrepareSandboxClone(t.Context(), r.state.root, r.git, r.project, io.Discard); err != nil {
		t.Fatal(err)
	}
	r.relaunch(ModeHold, false, PushAllow{})
	clone := r.state.ClonePath()
	refs := []string{"refs/remotes/fork/main", "refs/tags/cut"}
	if got := r.run(clone, "for-each-ref", refs[0], refs[1]); got != "" {
		t.Fatal("unexpected refs", got)
	}
	r.sandbox(clone, "fetch", "--tags", "fork")
	for _, ref := range refs {
		if r.run(clone, "rev-parse", ref) != tip {
			t.Fatal(ref)
		}
	}
}

func TestShallowRefresh(t *testing.T) {
	for _, source := range []string{"sandbox", "upstream"} {
		t.Run(source, func(t *testing.T) {
			r := startReviewFixture(t, ModeHold, true)
			clone := r.state.ClonePath()
			prepareReviewForTest(t, r, "sandbox-work")
			fetch := func() error { return gitCommand(t.Context(), r.git, r.project, "jailbox", "fetch", "jailbox").Run() }
			if err := fetch(); err != nil {
				t.Fatal(err)
			}
			repo := filepath.Join(clone, ".git")
			ref := "sandbox-work"
			if source == "upstream" {
				repo = r.upstream
				ref = "main"
				r.advance(repo, ref, "missing")
				r.advance(repo, ref, "cut")
			} else {
				r.sandbox(clone, "commit", "-qm", "missing", "--allow-empty")
				r.sandbox(clone, "commit", "-qm", "cut", "--allow-empty")
			}
			tip := r.run(repo, "rev-parse", ref)
			r.write(repo, "shallow", tip+"\n")
			_, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard)
			if err == nil || !strings.Contains(err.Error(), ref) || !strings.Contains(err.Error(), "--unshallow REMOTE") {
				t.Fatal(err)
			}
			r.run(repo, "branch", "ordinary", r.base)
			if _, err := r.reviewProject().prepare(t.Context(), "sandbox-work", io.Discard); err == nil || !strings.Contains(err.Error(), ref) {
				t.Fatal("accepted partial update", err)
			}
			if source == "upstream" {
				out, err := r.try(clone, "fetch", "origin")
				r.expectRefused(out, err, "--unshallow REMOTE")
			}
			for _, running := range []bool{true, false} {
				if !running {
					if err := os.Remove(r.sshConfig); err != nil {
						t.Fatal(err)
					}
				}
				if err := fetch(); (err == nil) != (source == "upstream") {
					t.Fatal(running, err)
				}
			}
			r.write(r.root, "ssh_config", "Host fixture\n")
			if err := os.Remove(filepath.Join(repo, "shallow")); err != nil {
				t.Fatal(err)
			}
			prepareReviewForTest(t, r, "sandbox-work")
			r.write(repo, "shallow", r.base+"\n")
			prepareReviewForTest(t, r, "sandbox-work")
			if err := fetch(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPrefixedShallowWarning(t *testing.T) {
	w := shallowWarnings{source: "the sandbox"}
	for _, part := range []string{strings.Repeat("x", 70000), "remote: login banner warning: rejected refs/heads/a\"b because shallow roots", " are not allowed to be updated\n", strings.Repeat("z", 5000)} {
		io.WriteString(&w, part)
	}
	if w.failure == nil || !strings.Contains(w.failure.Error(), `"refs/heads/a\"b"`) {
		t.Fatal(w.failure)
	}
}
