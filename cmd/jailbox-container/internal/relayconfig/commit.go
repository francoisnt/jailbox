package relayconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/gitendpoint"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func CheckCommit(diagnostics io.Writer) error {
	git, err := imagegit.Path()
	if err == nil {
		err = checkCommit(git, relayURL(forwardproto.CheckRemote), diagnostics)
	}
	if err != nil {
		reportCommitCheckFailure(diagnostics, err)
	}
	return err
}

type commitCheckRefused struct{ reason string }

func (commitCheckRefused) Error() string {
	return "the jailbox commit check refused the staged changes"
}

func reportCommitCheckFailure(diagnostics io.Writer, err error) {
	var refusal commitCheckRefused
	if errors.As(err, &refusal) {
		fmt.Fprintln(diagnostics, reviewprotocol.TerminalText([]byte(refusal.reason)))
		if !strings.Contains(refusal.reason, pathpolicy.RulesFile) {
			fmt.Fprintln(diagnostics, "See", pathpolicy.RulesFile)
		}
		fmt.Fprintln(diagnostics, "Use git commit --no-verify to commit anyway, including when fixing an earlier commit.")
		return
	}
	fmt.Fprintln(diagnostics, "Use git commit --no-verify to commit anyway.")
}

func commitCheckRefusal(porcelain string) (string, bool) {
	for line := range strings.Lines(porcelain) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 3)
		if len(fields) != 3 || fields[0] != "!" {
			continue
		}
		if reason, ok := strings.CutPrefix(fields[2], "[remote rejected] ("+forwardproto.CheckRefusal); ok {
			return strings.TrimSuffix(reason, ")"), true
		}
	}
	return "", false
}

// The hook pushes exactly one ref. Only an explicit approval-only rejection
// of that ref can permit the staged commit after a failed push.
func commitCheckNeedsApproval(porcelain string) bool {
	needsApproval := false
	for line := range strings.Lines(porcelain) {
		fields := strings.SplitN(strings.TrimSuffix(line, "\n"), "\t", 3)
		if len(fields) != 3 {
			continue
		}
		if needsApproval || fields[0] != "!" ||
			!strings.HasSuffix(fields[1], ":refs/heads/"+forwardproto.CheckRemote) ||
			!strings.HasPrefix(fields[2], "[remote rejected] ("+forwardproto.CheckNeedsApproval) {
			return false
		}
		needsApproval = true
	}
	return needsApproval
}

func checkCommit(git, target string, diagnostics io.Writer) error {
	// Git can provide a temporary index, particularly for -a and path
	// commits. Inherit the repository and index context of the hook.
	run := func(args ...string) (string, error) {
		output, err := exec.Command(git, args...).Output()
		return strings.TrimSuffix(string(output), "\n"), err
	}
	tree, err := run("write-tree")
	if err != nil {
		return errors.New("could not write the staged tree for the jailbox commit check")
	}
	args := []string{"-c", "commit.gpgSign=false", "commit-tree", tree, "-m", "jailbox commit check"}
	head, err := run("rev-parse", "--verify", "--quiet", "HEAD")
	var exit *exec.ExitError
	switch {
	case err == nil:
		args = append(args, "-p", head)
	case !errors.As(err, &exit) || exit.ExitCode() != 1:
		return errors.New("could not read HEAD for the jailbox commit check")
	}
	mergePath, err := run("rev-parse", "--git-path", "MERGE_HEAD")
	if err != nil {
		return errors.New("could not locate the merge parents for the jailbox commit check")
	}
	if merge, err := os.ReadFile(mergePath); err == nil {
		for _, parent := range strings.Fields(string(merge)) {
			args = append(args, "-p", parent)
		}
	} else if !os.IsNotExist(err) {
		return errors.New("could not read the merge parents for the jailbox commit check")
	}
	temporary := exec.Command(git, args...)
	temporary.Env = append(temporary.Environ(), commitCheckIdentity...)
	output, err := temporary.Output()
	if err != nil {
		return errors.New("could not prepare a temporary commit for the jailbox commit check")
	}
	commit := strings.TrimSuffix(string(output), "\n")
	endpoint, env, err := gitendpoint.Pin(os.Environ(), target)
	if err != nil {
		return fmt.Errorf("could not pin the jailbox commit check endpoint: %w", err)
	}
	// Git's push.negotiate can fetch from the resolved URL and rewrite it
	// again. The check transport negotiates this exact tip with its own pin.
	push := exec.Command(git, "-c", "push.negotiate=false", "-c", "push.pushOption=", "push", "--porcelain", "--quiet",
		"--no-verify", "--no-follow-tags", "--no-signed", "--recurse-submodules=no",
		"--", endpoint, commit+":refs/heads/"+forwardproto.CheckRemote)
	push.Env = append(env, "LC_ALL=C", forwardproto.CheckTipEnv+"="+commit)
	var porcelain, stderr bytes.Buffer
	push.Stdout, push.Stderr = &porcelain, &stderr
	err = push.Run()
	if stderr.Len() != 0 {
		// Sanitize complete diagnostics so pipe reads cannot split UTF-8.
		// Show progress on separate lines instead of overwriting remote text.
		text := bytes.ReplaceAll(stderr.Bytes(), []byte("\r\n"), []byte("\n"))
		text = bytes.ReplaceAll(text, []byte("\r"), []byte("\n"))
		if _, writeErr := io.WriteString(diagnostics, reviewprotocol.TerminalText(text)); writeErr != nil {
			return errors.Join(err, fmt.Errorf("could not print Git commit check diagnostics: %w", writeErr))
		}
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return fmt.Errorf("could not run Git for the jailbox commit check: %w", err)
		}
		if commitCheckNeedsApproval(porcelain.String()) {
			return nil
		}
		if reason, refused := commitCheckRefusal(porcelain.String()); refused {
			return commitCheckRefused{reason}
		}
		for line := range strings.Lines(porcelain.String()) {
			if strings.HasPrefix(line, "!\t") {
				fmt.Fprint(diagnostics, reviewprotocol.TerminalText([]byte(line)))
			}
		}
		return errors.New("the jailbox commit check did not pass")
	}
	return nil
}

var commitCheckIdentity = []string{
	"GIT_AUTHOR_NAME=Jailbox Check", "GIT_AUTHOR_EMAIL=check@jailbox.invalid",
	"GIT_COMMITTER_NAME=Jailbox Check", "GIT_COMMITTER_EMAIL=check@jailbox.invalid",
}
