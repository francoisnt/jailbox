package gitrelay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type reviewWorktree struct {
	directory string
	branch    string
}

func listReviewWorktrees(ctx context.Context, git, project string) ([]reviewWorktree, error) {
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
	var worktrees []reviewWorktree
	var current *reviewWorktree
	var needsHead bool
	invalid := func() error {
		return fixCheckout("Git could not report the worktree paths safely; repair the registrations or use Git 2.35 or newer")
	}
	for record := range bytes.SplitSeq(output, []byte{separator}) {
		line := string(record)
		switch {
		case line == "":
			if needsHead {
				return nil, invalid()
			}
			current = nil
		case current == nil:
			directory, ok := strings.CutPrefix(line, "worktree ")
			if !ok || !filepath.IsAbs(directory) {
				return nil, invalid()
			}
			worktrees = append(worktrees, reviewWorktree{directory: directory})
			current = &worktrees[len(worktrees)-1]
			needsHead = true
		case needsHead:
			id, hasHead := strings.CutPrefix(line, "HEAD ")
			if line != "bare" && (!hasHead || !validObjectID(id)) {
				return nil, invalid()
			}
			needsHead = false
		case strings.HasPrefix(line, "branch refs/heads/") && current.branch == "":
			current.branch = strings.TrimPrefix(line, "branch ")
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

func (state StateLayout) checkoutForReview(ctx context.Context, git, project, ref string) (string, error) {
	worktrees, err := listReviewWorktrees(ctx, git, project)
	if err != nil {
		return "", err
	}
	var checkout string
	for _, tree := range worktrees {
		if tree.branch == ref {
			if checkout != "" {
				return "", fixCheckout("the host branch has an ambiguous worktree; repair the worktree registrations")
			}
			checkout = tree.directory
		}
	}
	if checkout == "" {
		return "", nil
	}
	return state.resolveReviewWorktree(checkout)
}

func (state StateLayout) checkOtherReviewWorktrees(ctx context.Context, m LaunchManifest) error {
	current := string(m.Project)
	worktrees, err := listReviewWorktrees(ctx, string(m.Git), current)
	if err != nil {
		return err
	}
	projects := filepath.Dir(filepath.Dir(state.root))
	for _, tree := range worktrees {
		root, err := state.resolveReviewWorktree(tree.directory)
		if err != nil {
			return err
		}
		if root == current {
			continue
		}
		name := strconv.QuoteToASCII(tree.directory)
		err = checkWorktreeSandbox(filepath.Join(projects, worktreeProjectID(root)), root)
		if errors.Is(err, errReviewRelayInactive) {
			return fmt.Errorf("worktree %s has a sandbox running without the Git relay; stop that sandbox first", name)
		}
		if err != nil {
			return fmt.Errorf("could not determine sandbox state for worktree %s: %w", name, err)
		}
	}
	return nil
}

func (state StateLayout) resolveReviewWorktree(directory string) (string, error) {
	name := strconv.QuoteToASCII(directory)
	root, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", fmt.Errorf("could not resolve worktree %s; repair its Git worktree registration", name)
	}
	relay, err := os.Stat(state.root)
	if err != nil {
		return "", errors.New("could not inspect Git relay state while checking host worktrees")
	}
	// Compare directory identities so alternate spellings on a
	// case-insensitive filesystem are checked against the same boundary.
	for path := root; ; path = filepath.Dir(path) {
		info, err := os.Stat(path)
		if err != nil || !info.IsDir() {
			return "", fmt.Errorf("could not inspect worktree directory %s; repair its Git worktree registration", name)
		}
		if os.SameFile(info, relay) {
			return "", fmt.Errorf("worktree %s is inside Git relay state; move it outside that directory", name)
		}
		if filepath.Dir(path) == path {
			return root, nil
		}
	}
}

// worktreeProjectID hashes a canonical worktree path as project/hash.sh does.
func worktreeProjectID(root string) string {
	digest := sha256.Sum256([]byte(root))
	return hex.EncodeToString(digest[:6])
}

func checkWorktreeSandbox(projectState, project string) error {
	sshDir := filepath.Join(projectState, "ssh-generation")
	for _, dir := range []string{projectState, sshDir} {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			return nil
		} else if err != nil {
			return err
		}
		if _, err := OpenStateLayout(dir); err != nil {
			return errors.New("unsafe project or SSH generation directory")
		}
	}
	sshConfig := filepath.Join(sshDir, "ssh_config")
	for _, path := range []string{sshConfig, filepath.Join(sshDir, "key.pub")} {
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("unreadable or incomplete SSH generation; run jailbox stop in that worktree")
		}
	}
	// A first relay-off launch has credentials but no relay manifest. An
	// older manifest still needs to match the current credentials.
	m := LaunchManifest{SSHConfig: []byte(sshConfig)}
	relayDir := filepath.Join(projectState, "git-relay")
	if _, err := os.Lstat(relayDir); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		state, err := OpenStateLayout(relayDir)
		if err != nil {
			return err
		}
		recorded, err := state.readManifest()
		if err == nil {
			if string(recorded.Project) != project || string(recorded.SSHConfig) != sshConfig {
				return errors.New("the relay manifest belongs to another project or SSH directory")
			}
			m = recorded
		} else if !errors.Is(err, errNoLaunchManifest) {
			return err
		}
	}
	running, err := reviewSandboxState(m)
	if err == nil && !running {
		return errors.New("the SSH generation changed during inspection; retry the review")
	}
	return err
}
