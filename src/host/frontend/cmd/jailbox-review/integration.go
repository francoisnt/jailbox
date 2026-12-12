package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func offerIntegration(ctx context.Context, project string, p reviewprotocol.Prepared, input *bufio.Reader, output, diagnostics io.Writer) error {
	if len(p.Remote) == 0 {
		fmt.Fprintln(output, "Delivery is unavailable because this project has no usable review remote. Make sure git-remote-jailbox is on PATH, resolve any conflict with the reserved review remote name, then stop and relaunch with the relay to register the remote.")
		return nil
	}

	git, err := newIntegrationGit(ctx, project)
	if err != nil {
		return err
	}
	branch, remote := string(p.Branch), string(p.Remote)
	ref := "refs/heads/" + branch
	exists, checkout, err := git.branch(ctx, ref, diagnostics)
	if err != nil {
		return err
	}
	if checkout != "" && checkout != project {
		printIntegrationCommands(output, project, checkout, remote, branch, p.Candidate, exists)
		return nil
	}
	if _, err := fmt.Fprintf(output, "Bring %s into host branch %s? [y/N] ", p.Candidate, strconv.QuoteToASCII(branch)); err != nil {
		return err
	}
	answer, err := readAnswer(ctx, input)
	if err != nil {
		return err
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		printIntegrationCommands(output, project, checkout, remote, branch, p.Candidate, exists)
		return nil
	}

	// Keep the exact ref served by this fetch separate from old tracking refs
	// and from FETCH_HEAD, which any other fetch in this worktree can replace.
	fetched := "refs/jailbox/review-integration/" + rand.Text()
	defer func() {
		err := git.run(context.WithoutCancel(ctx), output, diagnostics, "update-ref", "-d", fetched)
		if err != nil {
			fmt.Fprintln(diagnostics, "Could not remove the temporary review fetch ref", fetched)
		}
	}()
	if err := git.run(ctx, output, diagnostics, "fetch", "--no-tags", "--no-recurse-submodules",
		"--no-write-fetch-head", "--refmap=", "--", remote, ref+":"+fetched); err != nil {
		return fmt.Errorf("the review remote did not deliver branch %s: %w", strconv.QuoteToASCII(branch), err)
	}
	contained, err := git.ancestor(ctx, p.Candidate, fetched, diagnostics)
	if err != nil {
		return err
	}
	if !contained {
		return fmt.Errorf("the fetched branch %s does not contain approved commit %s", strconv.QuoteToASCII(branch), p.Candidate)
	}

	exists, checkout, err = git.branch(ctx, ref, diagnostics)
	if err != nil {
		return err
	}
	switch {
	case !exists:
		return git.run(ctx, output, diagnostics, "branch", "--", branch, p.Candidate)
	case checkout == project:
		return git.run(ctx, output, diagnostics, "merge", "--", p.Candidate)
	case checkout != "":
		printIntegrationCommands(output, project, checkout, remote, branch, p.Candidate, true)
		return nil
	default:
		continues, err := git.ancestor(ctx, ref, p.Candidate, diagnostics)
		if err != nil {
			return err
		}
		if !continues {
			printIntegrationCommands(output, project, "", remote, branch, p.Candidate, true)
			return nil
		}
		// Update the unchecked-out branch through Git. The inspection
		// above covers linked worktrees, which Git 2.34 fetch does not.
		return git.run(ctx, output, diagnostics, "fetch", "--no-tags", "--no-recurse-submodules",
			"--no-write-fetch-head", "--refmap=", "--", ".", p.Candidate+":"+ref)
	}
}

type integrationGit struct {
	project string
	env     []string
}

func newIntegrationGit(ctx context.Context, project string) (integrationGit, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--local-env-vars")
	cmd.Dir = project
	names, err := cmd.Output()
	if err != nil {
		return integrationGit{}, fmt.Errorf("git could not list repository-local environment variables: %w", err)
	}
	// Review already selected the project from its directory. Inherited
	// Git context (such as a hook's GIT_DIR or GIT_INDEX_FILE) must not
	// redirect the integration. Keep the caller's Git configuration.
	local := strings.Fields(string(names))
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return !strings.HasPrefix(name, "GIT_CONFIG") && name != "GIT_NO_REPLACE_OBJECTS" && slices.Contains(local, name)
	})
	return integrationGit{project, env}, nil
}

func (git integrationGit) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir, cmd.Env = git.project, git.env
	return cmd
}

func (git integrationGit) run(ctx context.Context, output, diagnostics io.Writer, args ...string) error {
	cmd := git.command(ctx, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, output, diagnostics
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("git %s failed: %w", args[0], err)
	}
	return nil
}

func (git integrationGit) ancestor(ctx context.Context, ancestor, tip string, diagnostics io.Writer) (bool, error) {
	cmd := git.command(ctx, "--no-replace-objects", "merge-base", "--is-ancestor", "--", ancestor, tip)
	cmd.Stderr = diagnostics
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("git could not check commit ancestry: %w", err)
	}
	return true, nil
}

func (git integrationGit) branch(ctx context.Context, ref string, diagnostics io.Writer) (bool, string, error) {
	// Git's branch and fetch commands can follow a symbolic branch and update
	// a different ref. for-each-ref omits broken symbolic refs altogether.
	symbolic := git.command(ctx, "symbolic-ref", "--quiet", ref)
	symbolic.Stderr = diagnostics
	target, err := symbolic.Output()
	if err == nil {
		return false, "", fmt.Errorf("host branch %s is a symbolic reference to %s; integrate the approved commit manually",
			strconv.QuoteToASCII(strings.TrimPrefix(ref, "refs/heads/")), strconv.QuoteToASCII(strings.TrimSuffix(string(target), "\n")))
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return false, "", fmt.Errorf("git could not inspect host branch: %w", err)
	}

	cmd := git.command(ctx, "for-each-ref", "--format=%(refname)%00%(worktreepath)%00", "--", ref)
	cmd.Stderr = diagnostics
	output, err := cmd.Output()
	if err != nil {
		return false, "", fmt.Errorf("git could not inspect host branch: %w", err)
	}
	path, ok := bytes.CutPrefix(output, []byte(ref+"\x00"))
	if !ok {
		return false, "", nil
	}
	path, _, ok = bytes.Cut(path, []byte{0})
	if !ok {
		return false, "", errors.New("git could not report the branch checkout")
	}
	if len(path) == 0 {
		return true, "", nil
	}
	checkout, err := filepath.EvalSymlinks(string(path))
	if err != nil {
		return false, "", fmt.Errorf("git reported an unavailable worktree %s: %w", strconv.QuoteToASCII(string(path)), err)
	}
	return true, checkout, nil
}

func printIntegrationCommands(output io.Writer, project, checkout, remote, branch, commit string, exists bool) {
	fmt.Fprintf(output, "To integrate manually from %s, run:\n", strconv.QuoteToASCII(project))
	fmt.Fprintf(output, "  (cd -- %s && git fetch --no-tags --no-recurse-submodules --refmap= -- %s %s &&\n",
		reviewprotocol.ShellQuote(project), reviewprotocol.ShellQuote(remote), reviewprotocol.ShellQuote("refs/heads/"+branch))
	fmt.Fprintf(output, "   git --no-replace-objects merge-base --is-ancestor %s FETCH_HEAD &&\n", reviewprotocol.ShellQuote(commit))
	switch {
	case !exists:
		fmt.Fprintf(output, "   git branch -- %s %s)\n", reviewprotocol.ShellQuote(branch), reviewprotocol.ShellQuote(commit))
	case checkout == "":
		fmt.Fprintf(output, "   git switch -- %s && git merge -- %s)\n", reviewprotocol.ShellQuote(branch), reviewprotocol.ShellQuote(commit))
	default:
		fmt.Fprintf(output, "   cd -- %s && git merge -- %s)\n", reviewprotocol.ShellQuote(checkout), reviewprotocol.ShellQuote(commit))
	}
}
