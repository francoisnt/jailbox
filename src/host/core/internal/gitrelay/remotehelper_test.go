package gitrelay

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// The test executable runs the production review helper, proc-receive hook,
// and relay transfer. It also provides a destination that drops push status.
func TestMain(m *testing.M) {
	ctx := context.Background()
	var err error
	switch {
	case filepath.Base(os.Args[0]) == "git-remote-jailbox":
		var directory string
		if directory, err = os.Getwd(); err == nil {
			err = RunReviewHelper(ctx, os.Args[1:], directory, os.Getenv("XDG_STATE_HOME"), os.Stdin, os.Stdout, os.Stderr)
		}
	case len(os.Args) == 3 && os.Args[2] == "git-proc-receive":
		err = ProcReceive(ctx, os.Stdin, os.Stdout)
	case filepath.Base(os.Args[0]) == "receive-without-report" && len(os.Args) == 2:
		err = receiveWithoutReport(os.Getenv("RELAY_TEST_GIT"), os.Args[1])
	case len(os.Args) == 4 && os.Args[1] == "relay-transfer":
		// The transfer runs in the launch environment, not the sandbox Git's.
		os.Setenv("GIT_CONFIG_GLOBAL", os.Getenv("RELAY_TEST_GLOBAL"))
		ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
		defer cancel()
		if ready := os.Getenv("RELAY_TEST_TRANSFER_PID"); ready != "" {
			if err := os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
		}
		var input io.Reader = os.Stdin
		path := os.Getenv("RELAY_TEST_CHECK_BYTES")
		counting := path != "" && os.Args[2] == "jailbox-check"
		counter := &checkTransferCounter{reader: input}
		if counting {
			input = counter
		}
		start := time.Now()
		haves := os.Getenv("RELAY_TEST_CHECK_HAVES")
		err = Transfer(ctx, os.Getenv("RELAY_TEST_DIR"), os.Args[2], os.Args[3], input, os.Stdout, os.Stderr, haves)
		if counting {
			file, logErr := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
			if logErr != nil {
				fmt.Fprintln(os.Stderr, logErr)
				os.Exit(1)
			}
			_, logErr = fmt.Fprintln(file, os.Args[3], counter.bytes, time.Since(start).Microseconds())
			if closeErr := file.Close(); logErr != nil || closeErr != nil {
				fmt.Fprintln(os.Stderr, "could not record Git check transfer")
				os.Exit(1)
			}
		}
		if status, ok := err.(ExitStatus); ok {
			os.Exit(int(status))
		}
	default:
		os.Exit(m.Run())
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
	os.Exit(0)
}

type checkTransferCounter struct {
	reader io.Reader
	bytes  int
}

func (counter *checkTransferCounter) Read(data []byte) (int, error) {
	n, err := counter.reader.Read(data)
	counter.bytes += n
	return n, err
}

// fakeSSH replaces ssh on PATH: it runs upload-pack in the disposable clone
// that stands in for the sandbox project.
func fakeSSH(t *testing.T, root, git, clone string) {
	t.Helper()
	bin := filepath.Join(root, "fake-ssh-bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexec '%s' upload-pack '%s'\n", git, clone)
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func installReviewHelper(t *testing.T, r relayFixture) {
	t.Helper()
	bin := filepath.Join(r.root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, filepath.Join(bin, "git-remote-jailbox")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("XDG_STATE_HOME", r.stateHome)
}

func TestReviewReportKeepsOrdinaryAndMergeNotices(t *testing.T) {
	findings := []Violation{{"policy", pathpolicy.Review}}
	first := CommitComparison{Commit: strings.Repeat("a", 40), Violations: findings}
	second := CommitComparison{Commit: strings.Repeat("b", 40), Parent: first.Commit, Violations: findings}
	merge := CommitComparison{Commit: strings.Repeat("c", 40), Parent: second.Commit, Violations: findings, merge: true}
	const ordinary = "jailbox: branch \"work\" requires review of \"policy\"\n"
	merged := "jailbox: branch \"work\" requires review of \"policy\" in commit cccccccccccc relative to parent " + second.Commit + "\n"
	for _, comparisons := range []HistoryResult{{merge, second, first}, {first, second, merge}} {
		var diagnostics strings.Builder
		reportReviewChanges(&diagnostics, "refs/heads/work", comparisons)
		got := diagnostics.String()
		if got != ordinary+merged && got != merged+ordinary {
			t.Errorf("review report = %q, want one ordinary notice and one selected-parent notice", got)
		}
	}
}

func TestNativeReviewRemote(t *testing.T) {
	r := newRelayFixture(t, ModeHold, false)
	ctx := context.Background()
	clone := r.state.ClonePath()
	installReviewHelper(t, r)
	client := func(args ...string) (string, error) {
		cmd := gitCommand(ctx, r.git, r.project, "jailbox", args...)
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	// Stopped (no SSH generation) before any checked snapshot exists.
	if output, err := client("fetch", "jailbox"); err == nil || !strings.Contains(output, "no checked Git review state") {
		t.Fatalf("unchecked empty cache: %v, %s", err, output)
	}
	r.sandbox(clone, "checkout", "-q", "-b", "work")
	r.write(clone, "tracked", "sandbox work")
	r.sandbox(clone, "commit", "-qam", "work")
	good := r.sandbox(clone, "rev-parse", "HEAD")
	r.sandbox(clone, "checkout", "-q", "-b", "refused")
	r.write(clone, "protected", "unchecked change")
	r.sandbox(clone, "commit", "-qam", "refused")
	bad := r.sandbox(clone, "rev-parse", "HEAD")
	// Running: a fetch copies the sandbox branches and serves checked ones.
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fakeSSH(t, r.root, r.git, clone)
	output, err := client("fetch", "jailbox")
	if err != nil || !strings.Contains(output, `not serving branch "refused"`) || !strings.Contains(output, `"protected"`) {
		t.Fatalf("live review fetch: %v, %s", err, output)
	}
	if got := r.run(r.project, "rev-parse", "refs/remotes/jailbox/work"); got != good {
		t.Errorf("checked tracking tip = %s, want %s", got, good)
	}
	if got := r.run(r.project, "rev-parse", "HEAD"); got != r.base {
		t.Error("review fetch changed the host branch")
	}
	if _, err := client("cat-file", "-e", bad); err == nil {
		t.Error("refused object reached the host repository")
	}
	if output, err := client("push", "jailbox", "main"); err == nil || !strings.Contains(output, "read-only") {
		t.Fatalf("review push refusal: %v, %s", err, output)
	}
	// Stopped: the last checked snapshot is served with a note.
	if err := os.Remove(r.sshConfig); err != nil {
		t.Fatal(err)
	}
	r.sandbox(clone, "checkout", "-q", "work")
	r.write(clone, "tracked", "newer work")
	r.sandbox(clone, "commit", "-qam", "newer")
	if output, err := client("fetch", "jailbox"); err != nil || !strings.Contains(output, "Sandbox stopped") {
		t.Fatalf("stopped review fetch: %v, %s", err, output)
	}
	if got := r.run(r.project, "rev-parse", "refs/remotes/jailbox/work"); got != good {
		t.Errorf("stopped fetch served unchecked work: %s", got)
	}
	// A later SSH generation with no relay cannot replace the previous
	// sandbox's checked history. Only the matching generation is live.
	keyPath := filepath.Join(filepath.Dir(r.sshConfig), "key.pub")
	originalKey, err := os.ReadFile(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte("different launch"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(r.sshConfig, []byte("Host fixture\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if output, err := client("fetch", "jailbox"); err != nil || !strings.Contains(output, "relay inactive") {
		t.Fatalf("review from an inactive generation: %v, %s", err, output)
	}
	if got := r.run(r.project, "rev-parse", "refs/remotes/jailbox/work"); got != good {
		t.Error("inactive generation replaced checked review state")
	}
	if err := os.WriteFile(keyPath, originalKey, 0600); err != nil {
		t.Fatal(err)
	}
	// Running again: deleted sandbox branches are pruned.
	r.sandbox(clone, "checkout", "-q", "main")
	r.sandbox(clone, "branch", "-qD", "refused", "work")
	if output, err := client("fetch", "--prune", "jailbox"); err != nil {
		t.Fatalf("native review prune: %v, %s", err, output)
	}
	if refs := r.run(r.project, "for-each-ref", "--format=%(refname)", "refs/remotes/jailbox/"); refs != "refs/remotes/jailbox/main" {
		t.Errorf("review refs after prune: %q", refs)
	}
	// --clean removes the remote and its tracking refs.
	if err := RemoveReview(ctx, r.state.root, r.git, true, os.Stderr); err != nil {
		t.Fatal(err)
	}
	if remotes := r.run(r.project, "remote"); strings.Contains(remotes, "jailbox") {
		t.Errorf("review remote remains: %q", remotes)
	}
	if refs := r.run(r.project, "for-each-ref", "refs/remotes/jailbox/"); refs != "" {
		t.Errorf("review refs remain: %q", refs)
	}
}
