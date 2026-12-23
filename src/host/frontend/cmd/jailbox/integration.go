package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

func offerIntegration(ctx context.Context, project string, p reviewprotocol.Prepared, choose func(string) (string, error), output, diagnostics io.Writer) error {
	// Review is complete. Integration is optional.
	if err := integrateReviewedCommit(ctx, project, p, choose, output, diagnostics); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fmt.Fprintf(output, "Integration stopped because %v. Run jailbox review again to retry integration.\n", err)
	}
	return nil
}

func integrateReviewedCommit(ctx context.Context, project string, p reviewprotocol.Prepared, choose func(string) (string, error), output, diagnostics io.Writer) error {
	branch, remote := string(p.Branch), string(p.Remote)
	if remote == "" {
		fmt.Fprintln(output, "Delivery is unavailable because this project has no usable review remote. Make sure git-remote-jailbox is on PATH, resolve any conflict with the reserved review remote name, then run jailbox stop (keeps persistent homes and deletes ephemeral homes). Repeat your original relay launch with any --config selection or matching machine environment to register the remote.")
		if len(p.Commits) > 0 {
			_, err := choose("(q) quit [quit] ")
			return err
		}
		return nil
	}
	if remote != "jailbox" {
		fmt.Fprintf(output, "Use the review remote %s for this worktree.\n", strconv.QuoteToASCII(remote))
	}
	git, err := newIntegrationGit(ctx, project)
	if err != nil {
		return err
	}
	ref := "refs/heads/" + branch
	exists, checkout, err := git.branch(ctx, ref, diagnostics)
	if err != nil {
		return err
	}
	if checkout != "" && checkout != project {
		printIntegrationCommands(output, project, checkout, remote, branch, p.Candidate, exists)
		if len(p.Commits) > 0 {
			_, err := choose("(q) quit [quit] ")
			return err
		}
		return nil
	}
	answer, err := choose(fmt.Sprintf("Bring %s into host branch %s? (y) yes or (n) no [y/N] ", p.Candidate, strconv.QuoteToASCII(branch)))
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
		return fmt.Errorf("the fetched branch %s does not contain reviewed commit %s", strconv.QuoteToASCII(branch), p.Candidate)
	}

	exists, checkout, err = git.branch(ctx, ref, diagnostics)
	if err != nil {
		return err
	}
	switch {
	case !exists:
		if err := git.run(ctx, output, diagnostics, "branch", "--", branch, p.Candidate); err != nil {
			return fmt.Errorf("host branch %s could not be created: %w", strconv.QuoteToASCII(branch), err)
		}
		return nil
	case checkout == project:
		err := git.run(ctx, output, diagnostics, "merge", "--", p.Candidate)
		if git.mergeConflicted(ctx, err) {
			fmt.Fprintln(output, "Resolve the merge conflicts, stage the fixes, and run git commit to finish the merge.")
			return nil
		}
		return err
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
		// The branch may be checked out after our inspection. Git 2.35+
		// checks linked worktrees during fetch before updating the branch.
		if !git.fetchChecksLinkedWorktrees(ctx) {
			fmt.Fprintln(output, "Automatically fast-forwarding an unchecked-out branch requires Git 2.35 or newer.")
			printIntegrationCommands(output, project, "", remote, branch, p.Candidate, true)
			return nil
		}
		if err := git.run(ctx, output, diagnostics, "fetch", "--no-tags", "--no-recurse-submodules",
			"--no-write-fetch-head", "--refmap=", "--", ".", p.Candidate+":"+ref); err != nil {
			return fmt.Errorf("the fast-forward of host branch %s failed: %w", strconv.QuoteToASCII(branch), err)
		}
		return nil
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

var integrationGitVersion = regexp.MustCompile(`^git version ([0-9]+)\.([0-9]+)(\.|\s|$)`)

func (git integrationGit) fetchChecksLinkedWorktrees(ctx context.Context) bool {
	version, err := git.command(ctx, "--version").Output()
	if err != nil {
		return false
	}
	match := integrationGitVersion.FindSubmatch(version)
	if match == nil {
		return false
	}
	major, majorErr := strconv.Atoi(string(match[1]))
	minor, minorErr := strconv.Atoi(string(match[2]))
	return majorErr == nil && minorErr == nil && (major > 2 || major == 2 && minor >= 35)
}

func (git integrationGit) mergeConflicted(ctx context.Context, mergeErr error) bool {
	// Git reports conflicts from this merge with status 1. Check the index
	// because other failures can return 1 too and squash merges omit MERGE_HEAD.
	var exit *exec.ExitError
	if !errors.As(mergeErr, &exit) || exit.ExitCode() != 1 {
		return false
	}
	entries, err := git.command(ctx, "ls-files", "--unmerged").Output()
	return err == nil && len(entries) != 0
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
		return false, "", fmt.Errorf("host branch %s is a symbolic reference to %s; integrate the reviewed commit manually",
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
