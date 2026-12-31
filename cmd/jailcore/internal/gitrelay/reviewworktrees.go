package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

func listReviewWorktrees(ctx context.Context, git, project string) ([]string, error) {
	output, err := gitCommand(ctx, git, project, "", "worktree", "list", "--porcelain", "-z").Output()
	separator := byte(0)
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 129 || ctx.Err() != nil {
			return nil, errors.New("could not inspect host worktrees")
		}
		// Git 2.34 lacks -z. Refuse paths Git cannot report safely.
		output, err = gitCommand(ctx, git, project, "", "worktree", "list", "--porcelain").Output()
		if err != nil {
			return nil, errors.New("could not inspect host worktrees")
		}
		separator = '\n'
	}
	var worktrees []string
	var inRecord bool
	var needsHead bool
	invalid := func() error {
		return errors.New("Git could not report the worktree paths safely; repair the registrations or use Git 2.35 or newer")
	}
	for record := range bytes.SplitSeq(output, []byte{separator}) {
		line := string(record)
		switch {
		case line == "":
			if needsHead {
				return nil, invalid()
			}
			inRecord = false
		case !inRecord:
			directory, ok := strings.CutPrefix(line, "worktree ")
			if !ok || !filepath.IsAbs(directory) {
				return nil, invalid()
			}
			worktrees = append(worktrees, directory)
			inRecord = true
			needsHead = true
		case needsHead:
			id, hasHead := strings.CutPrefix(line, "HEAD ")
			if line != "bare" && (!hasHead || !validObjectID(id)) {
				return nil, invalid()
			}
			needsHead = false
		case strings.HasPrefix(line, "branch refs/heads/"):
		case line == "detached" || line == "locked", strings.HasPrefix(line, "locked "), strings.HasPrefix(line, "prunable "):
		default:
			return nil, invalid()
		}
	}
	if len(worktrees) == 0 || needsHead {
		return nil, invalid()
	}
	return worktrees, nil
}

func (state StateLayout) checkReviewWorktrees(ctx context.Context, m LaunchManifest) error {
	current := string(m.Project)
	worktrees, err := listReviewWorktrees(ctx, string(m.Git), current)
	if err != nil {
		return err
	}
	for _, directory := range worktrees {
		if err := state.checkReviewWorktree(directory); err != nil {
			return err
		}
	}
	return nil
}

func (state StateLayout) checkReviewWorktree(directory string) error {
	name := strconv.QuoteToASCII(directory)
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return fmt.Errorf("could not resolve worktree %s; repair its Git worktree registration", name)
	}
	relay, err := os.Stat(state.root)
	if err != nil {
		return errors.New("could not inspect Git relay state while checking host worktrees")
	}
	// Compare directory identities so alternate spellings on a
	// case-insensitive filesystem are checked against the same boundary.
	for path := root; ; path = filepath.Dir(path) {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("could not inspect worktree directory %s; repair its Git worktree registration", name)
		}
		if os.SameFile(info, relay) {
			return fmt.Errorf("worktree %s is inside Git relay state; move it outside that directory", name)
		}
		if filepath.Dir(path) == path {
			return nil
		}
	}
}
