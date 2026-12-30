package forwardclient

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/forwardproto"
)

func TestPlainCheckNegotiatesOtherBranchesWithoutFetching(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Check Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "check@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Check Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "check@example.invalid")
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(git, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init", "-q", "--template=")
	run("commit", "--allow-empty", "-qm", "unrelated current branch")
	current := run("symbolic-ref", "--short", "HEAD")
	run("switch", "--orphan", "topic/check")
	run("commit", "--allow-empty", "-qm", "history shared by another branch")
	knownBranch := run("rev-parse", "HEAD")
	upstream := t.TempDir()
	run("init", "-q", "--bare", "--template=", upstream)
	run("push", "-q", upstream, "HEAD:refs/heads/fixture")
	run("switch", "--orphan", "tracking-fixture")
	run("commit", "--allow-empty", "-qm", "history kept by a remote-tracking ref")
	knownTracking := run("rev-parse", "HEAD")
	run("push", "-q", upstream, "HEAD:refs/heads/tracked")
	run("update-ref", "refs/remotes/origin/tracked", knownTracking)
	run("switch", current)
	run("branch", "-D", "tracking-fixture")
	address := (&url.URL{Scheme: "file", Path: upstream}).String()
	trace := filepath.Join(t.TempDir(), "packets")
	t.Setenv("GIT_TRACE_PACKET", trace)
	packets := func() string {
		t.Helper()
		data, err := os.ReadFile(trace)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	// A stock upload-pack may reply with a pack during have-only negotiation.
	// Inspect the client's actual offers here. The host relay tests exercise
	// the have-only reply and reuse of the acknowledged objects.
	negotiateCheckHaves(git, address)
	initial := packets()
	if !strings.Contains(initial, "fetch> have "+knownBranch) || !strings.Contains(initial, "fetch> have "+knownTracking) {
		t.Fatalf("check negotiation missed a non-current branch or a tracking ref: %s", initial)
	}
	if _, err := os.Stat(".git/FETCH_HEAD"); !os.IsNotExist(err) {
		t.Fatalf("check negotiation wrote FETCH_HEAD: %v", err)
	}
	run("config", "push.negotiate", "true")
	if got := negotiateCheckHaves(git, address); got != "" || packets() != initial {
		t.Fatal("check repeated native push negotiation")
	}
	run("config", "push.negotiate", "false")
	t.Setenv(forwardproto.CheckTipEnv, knownTracking)
	negotiateCheckHaves(git, address)
	exact := strings.TrimPrefix(packets(), initial)
	if !strings.Contains(exact, "fetch> have "+knownTracking) || strings.Contains(exact, "fetch> have "+knownBranch) {
		t.Fatalf("the hook's exact tip did not override the default branch tips: %s", exact)
	}
}
