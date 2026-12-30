package relayconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func TestCommitCheckUsesTemporaryIndexAndAllParents(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	t.Chdir(project)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Check Fixture")
	t.Setenv("GIT_AUTHOR_EMAIL", "check@example.invalid")
	t.Setenv("GIT_COMMITTER_NAME", "Check Fixture")
	t.Setenv("GIT_COMMITTER_EMAIL", "check@example.invalid")
	run := func(args ...string) string {
		t.Helper()
		output, err := exec.Command(git, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %q: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	write := func(path, contents string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "--template=")
	remotes := t.TempDir()
	remote := filepath.Join(remotes, "check")
	origin := filepath.Join(remotes, "origin")
	run("init", "-q", "--bare", "--template=", remote)
	run("init", "-q", "--bare", "--template=", origin)
	shim := filepath.Join(remotes, "relay-fixture")
	write(shim, `#!/bin/sh
set -eu
if [ -n "${CHECK_TEST_RESPONSE:-}" ]; then
    printf '%s' "$CHECK_TEST_DIAGNOSTIC" >&2
    printf '%s' "$CHECK_TEST_RESPONSE"
    exit 1
fi
if [ "$1" = "$CHECK_TEST_ORIGIN" ]; then
	: > "$CHECK_TEST_REDIRECTED"
fi
case "$2" in
git-upload-pack) GIT_PROTOCOL=version=2; export GIT_PROTOCOL; exec "$CHECK_TEST_GIT" upload-pack "$1";;
git-receive-pack) printf '%s\n' "$JAILBOX_CHECK_NEGOTIATION_TIP" > "$CHECK_TEST_TIP"; exec "$CHECK_TEST_GIT" receive-pack "$1";;
*) exit 2;;
esac
`)
	if err := os.Chmod(shim, 0700); err != nil {
		t.Fatal(err)
	}
	redirected := filepath.Join(remotes, "redirected")
	t.Setenv("CHECK_TEST_GIT", git)
	t.Setenv("CHECK_TEST_ORIGIN", origin)
	t.Setenv("CHECK_TEST_REDIRECTED", redirected)
	tipPath := filepath.Join(remotes, "check-tip")
	t.Setenv("CHECK_TEST_TIP", tipPath)
	checkURL := "ext::" + shim + " " + remote + " %S"
	originURL := "ext::" + shim + " " + origin + " %S"
	run("config", "protocol.ext.allow", "always")
	run("remote", "add", "origin", originURL)
	run("remote", "add", "jailbox-check", checkURL)
	run("config", "url."+originURL+".pushInsteadOf", checkURL)
	global := filepath.Join(remotes, "user.gitconfig")
	run("config", "--file", global, "url."+originURL+".insteadOf", checkURL)
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+originURL+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", checkURL)
	if got := run("remote", "get-url", "--push", "jailbox-check"); got != originURL {
		t.Fatal("fixture did not redirect the unpinned check remote")
	}
	run("config", "push.gpgSign", "true")
	run("config", "push.pushOption", "fixture-option")
	run("commit", "-q", "--allow-empty", "-m", "first")
	head := run("rev-parse", "HEAD")
	tree := run("rev-parse", "HEAD^{tree}")
	second := run("commit-tree", tree, "-p", head, "-m", "second")
	third := run("commit-tree", tree, "-p", head, "-m", "third")
	write(".git/MERGE_HEAD", second+"\n"+third+"\n")
	write("omitted", "only in the ordinary index\n")
	run("add", "omitted")
	t.Setenv("GIT_INDEX_FILE", filepath.Join(project, ".git", "temporary-index"))
	run("read-tree", head)
	write("included", "the change Git is committing\n")
	run("add", "included")
	run("config", "user.useConfigOnly", "true")
	for _, variable := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(variable, "")
	}
	if err := exec.Command(git, "var", "GIT_AUTHOR_IDENT").Run(); err == nil {
		t.Fatal("fixture still supplies a Git author identity")
	}
	var diagnostics bytes.Buffer
	if err := checkCommit(git, checkURL, &diagnostics); err != nil {
		t.Fatalf("commit check failed: %v: %s", err, &diagnostics)
	}
	t.Setenv("GIT_INDEX_FILE", "")
	if _, err := os.Stat(redirected); !os.IsNotExist(err) {
		t.Fatalf("commit check contacted the origin transport: %v", err)
	}
	if got := run("--git-dir="+origin, "for-each-ref"); got != "" {
		t.Fatalf("temporary commit was published to origin: %s", got)
	}
	tip, err := os.ReadFile(tipPath)
	if err != nil || strings.TrimSpace(string(tip)) != run("--git-dir="+remote, "rev-parse", "refs/heads/jailbox-check") {
		t.Fatalf("the transport did not get the temporary commit as its negotiation tip: %q, %v", tip, err)
	}
	if got := run("--git-dir="+remote, "show", "-s", "--format=%P", "refs/heads/jailbox-check"); got != head+" "+second+" "+third {
		t.Errorf("temporary commit has incorrect parents: %s", got)
	}
	if got := run("--git-dir="+remote, "ls-tree", "--name-only", "refs/heads/jailbox-check"); got != "included" {
		t.Errorf("temporary commit included the wrong staged files: %s", got)
	}
	if got := run("--git-dir="+remote, "show", "-s", "--format=%an <%ce>", "refs/heads/jailbox-check"); got != "Jailbox Check <check@jailbox.invalid>" {
		t.Errorf("temporary commit used an unexpected identity: %s", got)
	}
	if got := run("rev-parse", "HEAD"); got != head {
		t.Errorf("commit check moved HEAD: %s", got)
	}
	t.Setenv("CHECK_TEST_DIAGNOSTIC", "remote: café 🐈\rprogress\r\nnext\x1b\xff\xe2\n")
	const want = "remote: café 🐈\nprogress\nnext\\x1b\\xff\\xe2\n"
	for _, reason := range []string{
		"the Git relay is busy; retry the check",
		"the jailbox-check-history record exceeds 64 MiB",
		"invalid relay state",
		"unsafe\x1b[31m\u202e",
	} {
		line := "ERR " + reason + "\n"
		t.Setenv("CHECK_TEST_RESPONSE", fmt.Sprintf("%04x%s", len(line)+4, line))
		var log bytes.Buffer
		err := checkCommit(git, checkURL, &log)
		if err == nil {
			t.Fatal("accepted remote error")
		}
		reportCommitCheckFailure(&log, err)
		msg := log.String()
		prefix, _, _ := strings.Cut(reason, "\x1b")
		if !strings.HasPrefix(msg, want) || strings.Count(msg, prefix) != 1 || strings.ContainsAny(msg, "\x1b\u202e") ||
			!strings.Contains(msg, "--no-verify") || strings.Contains(msg, "reconnect") || strings.Contains(msg, "jailbox stop") {
			t.Errorf("wrong remote error: %q", msg)
		}
	}
	reader, writer := io.Pipe()
	reader.Close()
	defer writer.Close()
	if err := checkCommit(git, checkURL, writer); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost diagnostic write error: %v", err)
	}
}

func TestCommitCheckDistinguishesRefusalFromFailure(t *testing.T) {
	for _, tt := range []struct {
		name, status string
		refused      bool
	}{
		{"path refused", "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (" + forwardproto.CheckRefusal + "read-only path. See " + pathpolicy.RulesFile + ")\n", true},
		{"bounded refusal", "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (" + forwardproto.CheckRefusal + "read-only path...)\n", true},
		{"inspection failed", "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (the relay could not check the pushed history)\n", false},
		{"transport unavailable", "", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			reason, refused := commitCheckRefusal(tt.status)
			if refused != tt.refused || refused && !strings.Contains(reason, "read-only path") {
				t.Fatalf("got refusal %t with reason %q", refused, reason)
			}
			var diagnostics bytes.Buffer
			err := errors.New("check could not complete")
			if refused {
				err = commitCheckRefused{reason}
			}
			reportCommitCheckFailure(&diagnostics, err)
			message := diagnostics.String()
			if !strings.Contains(message, "--no-verify") {
				t.Fatalf("missing bypass guidance: %s", message)
			}
			if refused {
				if strings.Count(message, pathpolicy.RulesFile) != 1 || !strings.Contains(message, "fixing an earlier commit") || strings.Contains(message, "reconnect") {
					t.Fatalf("incorrect refusal guidance: %s", message)
				}
			} else if strings.Contains(message, "reconnect") || strings.Contains(message, "jailbox stop") {
				t.Fatalf("hook guessed a connection failure: %s", message)
			}
		})
	}
}

func TestCommitHookOnlyAllowsApprovalRefusalForItsCheck(t *testing.T) {
	review := "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (" + forwardproto.CheckNeedsApproval + "review-required change)\n"
	prohibited := "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (" + forwardproto.CheckRefusal + "protected change)\n"
	failed := "!\tHEAD:refs/heads/jailbox-check\t[remote rejected] (the relay could not check the pushed history)\n"
	for status, want := range map[string]bool{
		review: true, prohibited: false, failed: false, review + prohibited: false, review + failed: false,
		strings.ReplaceAll(review, "refs/heads/jailbox-check", "refs/heads/other"): false,
	} {
		if got := commitCheckNeedsApproval(status); got != want {
			t.Fatalf("approval-only status %q = %t, want %t", status, got, want)
		}
	}
}
