package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

type reviewRefusal struct {
	result  string
	message string
}

func (r reviewRefusal) Error() string { return r.message }

func reviewAgain(message string) error {
	return reviewRefusal{reviewprotocol.ReviewAgain, message}
}

func fixCheckout(message string) error {
	return reviewRefusal{reviewprotocol.FixCheckout, message}
}

func hostBranchCommit(ctx context.Context, git, project, ref string) (string, error) {
	out, err := gitCommand(ctx, git, project, "", "--no-replace-objects", "for-each-ref",
		"--format=%(refname)%00%(objectname)%00%(symref)", "--", ref).Output()
	if err != nil {
		return "", errors.New("could not inspect the host branch")
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Split(strings.TrimSuffix(line, "\n"), "\x00")
		if fields[0] != ref {
			continue
		}
		if len(fields) != 3 || !validObjectID(fields[1]) || fields[2] != "" {
			return "", errors.New("the host branch does not have a direct Git reference")
		}
		return fields[1], nil
	}
	return "", nil
}

func (project reviewProject) apply(ctx context.Context, branch, candidate, expected, token string, diagnostics io.Writer) error {
	admission, err := BeginTransfer(ctx, project.relayDir)
	if err != nil {
		return reviewAgain("Git relay state is unavailable; launch the sandbox with the Git relay")
	}
	defer admission.Close()
	state, m, err := openHostReview(ctx, project.relayDir, project.root)
	if err != nil {
		return reviewAgain(err.Error())
	}
	if _, err := reviewSandboxState(m); err != nil {
		return reviewAgain(err.Error())
	}
	lock, err := state.reviewApplyLock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	// A relay-off launch publishes its generation before draining admissions.
	// Once this check passes, it must wait until we finish with host Git.
	if _, err := reviewSandboxState(m); err != nil {
		return reviewAgain(err.Error())
	}
	ctx = superviseTransfers(ctx, lock)
	git, root := string(m.Git), string(m.Project)
	if err := state.checkOtherReviewWorktrees(ctx, m); err != nil {
		return reviewAgain(err.Error())
	}
	ref, err := hostReviewRef(ctx, m, branch)
	if err != nil {
		return err
	}
	if !validObjectID(candidate) || len(candidate) != len(m.Commit) ||
		(expected != "" && (!validObjectID(expected) || len(expected) != len(candidate))) {
		return reviewAgain("the candidate, expected commit or review token is invalid")
	}

	expectedAt := func(directory string) error {
		actual, err := hostBranchCommit(ctx, git, directory, ref)
		if err != nil {
			return err
		}
		if actual != expected {
			return reviewAgain(fmt.Sprintf("host branch %s moved (expected %s, found %s)",
				strconv.QuoteToASCII(branch), describeCommit(expected), describeCommit(actual)))
		}
		return nil
	}
	if err := expectedAt(root); err != nil {
		return err
	}
	bases, err := state.recoverReviewedCommit(ctx, m, branch, candidate, expected, token, diagnostics)
	if err != nil {
		return err
	}
	if err := checkReviewFastForward(ctx, git, root, expected, candidate); err != nil {
		return err
	}
	worktree, err := state.checkoutForReview(ctx, git, root, ref)
	if err != nil {
		return err
	}
	if worktree != "" {
		if expected == "" {
			return fixCheckout("the branch is checked out without a commit; switch or initialize that worktree, then review again")
		}
		if err := checkReviewCheckoutPaths(ctx, git, worktree, expected, candidate); err != nil {
			return err
		}
		if err := checkReviewCheckoutClean(ctx, git, worktree); err != nil {
			return err
		}
	}
	// Check trust after copying objects and inspecting the checkout, before
	// the final branch check and update.
	if err := state.verifyReviewBases(ctx, m, bases); err != nil {
		return err
	}
	if worktree == "" {
		return updateReviewedRef(ctx, git, root, ref, candidate, expected, expectedAt, diagnostics)
	}
	return mergeReviewedCommit(ctx, git, worktree, ref, candidate, expectedAt, diagnostics)
}

func describeCommit(id string) string {
	if id == "" {
		return "no branch"
	}
	return id
}

func (state StateLayout) recoverReviewedCommit(ctx context.Context, m LaunchManifest, branch, candidate, expected, token string, diagnostics io.Writer) ([]string, error) {
	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	ctx = superviseTransfers(ctx, lock)
	git, project, retained := string(m.Git), string(m.Project), state.retainedReviews()
	if err := requireBareRepository(ctx, git, retained); err != nil {
		return nil, reviewAgain("the reviewed candidate is unavailable")
	}
	review, err := loadReview(ctx, git, retained, branch, candidate, expected, token)
	if err != nil {
		return nil, reviewAgain(err.Error())
	}
	// Check the retained graph independently of host and mirror objects.
	if !reviewObjectsReadable(ctx, git, retained, candidate) {
		return nil, reviewAgain("the reviewed candidate's objects are missing or damaged")
	}
	state.warnReviewMovement(ctx, m, retained, string(review.SandboxBranch), candidate, diagnostics)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := copyReviewObjects(ctx, git, retained, project, candidate); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, reviewAgain("the reviewed candidate could not be recovered from retained objects")
	}
	return review.Bases, nil
}

func (state StateLayout) verifyReviewBases(ctx context.Context, m LaunchManifest, bases []string) error {
	if len(bases) == 0 {
		return nil
	}
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return err
	}
	defer release()
	git, project := string(m.Git), string(m.Project)
	trusted, objects, err := trustedReviewHistory(ctx, git, project, string(m.Review), mirrors)
	if err != nil {
		return err
	}
	inspect := withObjectDirectories(ctx, objects)
	lost, err := historyRevisions(inspect, git, state.retainedReviews(), bases, trusted, "--max-count=1")
	if err != nil {
		return reviewAgain("the reviewed base commits could not be verified against trusted history")
	}
	if len(lost) != 0 {
		return reviewAgain("base commit " + strings.TrimSpace(string(lost)) + " is no longer in trusted history")
	}
	return nil
}

func checkReviewFastForward(ctx context.Context, git, project, expected, candidate string) error {
	if expected == "" {
		return nil
	}
	cmd := gitCommand(ctx, git, project, "", "--no-replace-objects", "merge-base", "--is-ancestor", expected, candidate)
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return reviewRefusal{reviewprotocol.MergeByHand, "the candidate does not fast-forward the host branch; merge it by hand"}
	}
	return reviewAgain("could not verify the history of the reviewed candidate and host branch")
}

func (state StateLayout) warnReviewMovement(ctx context.Context, m LaunchManifest, repository, branch, candidate string, diagnostics io.Writer) {
	ref := "refs/heads/" + branch
	running, err := reviewSandboxRunning(m)
	if err == nil && running {
		current, tip, err := sandboxReviewHead(ctx, m, repository)
		if err != nil || current != ref || tip != candidate {
			fmt.Fprintf(diagnostics, "jailbox: the sandbox branch changed or could not be checked; using the approved commit %s.\n", candidate)
		}
		return
	}
	served, err := state.CachePath(ServedCache, "")
	if err == nil && requireChecked(served) == nil {
		tips, err := branchTips(ctx, string(m.Git), served)
		if err == nil && tips[ref] != candidate {
			fmt.Fprintf(diagnostics, "jailbox: the last checked sandbox snapshot has changed; using the approved commit %s.\n", candidate)
		}
	}
}

func updateReviewedRef(ctx context.Context, git, project, ref, candidate, expected string, expectedAt func(string) error, diagnostics io.Writer) error {
	if expected == "" {
		expected = strings.Repeat("0", len(candidate))
	}
	cmd := registrationGit(ctx, git, project, "--no-replace-objects", "update-ref", "--no-deref", "-m", "jailbox review", ref, candidate, expected)
	cmd.Stdout, cmd.Stderr = diagnostics, diagnostics
	if err := cmd.Run(); err != nil {
		if moved := expectedAt(project); moved != nil {
			return moved
		}
		return fmt.Errorf("could not update the host branch: %w", err)
	}
	return nil
}

func mergeReviewedCommit(ctx context.Context, git, worktree, ref, candidate string, expectedAt func(string) error, diagnostics io.Writer) error {
	head, err := gitCommand(ctx, git, worktree, "", "symbolic-ref", "--quiet", "HEAD").Output()
	if err != nil || string(head) != ref+"\n" {
		return fixCheckout("the worktree changed branches; return it to the reviewed branch or run review again")
	}
	if err := expectedAt(worktree); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Keep Git's automatic maintenance under the admission too. Protect
	// ignored files even if one appeared since the checkout inspection.
	branch := strings.TrimPrefix(ref, "refs/heads/")
	// Pass the empty merge options separately, since branch names can
	// contain '='. An explicit strategy also overrides pull.twohead.
	const mergeOptions = "JAILBOX_REVIEW_MERGE_OPTIONS"
	cmd := registrationGit(ctx, git, worktree, "--no-replace-objects",
		"--config-env=branch."+branch+".mergeOptions="+mergeOptions,
		"-c", "maintenance.autoDetach=false", "-c", "gc.autoDetach=false", "merge", "--ff-only", "--strategy=ort",
		"--no-overwrite-ignore", "--no-autostash", "--no-edit", candidate)
	cmd.Env = append(cmd.Env, mergeOptions+"=", "LC_ALL=C")
	output, err := cmd.CombinedOutput()
	if len(output) != 0 {
		fmt.Fprintln(diagnostics, reviewprotocol.TerminalText(output))
	}
	if err != nil {
		message := string(output)
		if strings.Contains(message, "would be overwritten by merge") || strings.Contains(message, "would be removed by merge") {
			return fixCheckout("Git found files in the way of the merge: " + strings.TrimSpace(reviewprotocol.TerminalText(output)))
		}
		return fmt.Errorf("could not fast-forward the checked-out branch: %w", err)
	}
	actual, err := hostBranchCommit(ctx, git, worktree, ref)
	if err != nil {
		return fmt.Errorf("could not confirm that host branch %s advanced to %s: %w", strconv.QuoteToASCII(branch), candidate, err)
	}
	if actual != candidate {
		return fmt.Errorf("host branch %s did not advance to %s (found %s)", strconv.QuoteToASCII(branch), candidate, describeCommit(actual))
	}
	return nil
}

func checkReviewCheckoutClean(ctx context.Context, git, worktree string) error {
	flags, err := gitCommand(ctx, git, worktree, "", "-c", "core.fsmonitor=false", "-c", "core.sparseCheckout=false",
		"ls-files", "-v", "-z").Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fixCheckout(fmt.Sprintf("could not inspect index flags in worktree %s; restore access or merge by hand", strconv.QuoteToASCII(worktree)))
	}
	for record := range bytes.SplitSeq(flags, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		if len(record) < 3 || record[1] != ' ' {
			return fixCheckout("Git could not report index flags safely; merge by hand")
		}
		var flag, clear string
		switch tag := record[0]; {
		case tag == 's':
			flag, clear = "skip-worktree and assume-unchanged", "--no-skip-worktree --no-assume-unchanged"
		case tag == 'S':
			flag, clear = "skip-worktree", "--no-skip-worktree"
		case tag >= 'a' && tag <= 'z':
			flag, clear = "assume-unchanged", "--no-assume-unchanged"
		default:
			continue
		}
		return fixCheckout(fmt.Sprintf("worktree %s has %s set on %s; use git update-index %s -- followed by that path, or merge by hand",
			strconv.QuoteToASCII(worktree), flag, strconv.QuoteToASCII(string(record[2:])), clear))
	}
	status, err := gitCommand(ctx, git, worktree, "", "--no-optional-locks", "-c", "core.fsmonitor=false",
		"status", "--porcelain=v1", "-z", "--untracked-files=no", "--ignore-submodules=none").Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fixCheckout(fmt.Sprintf("could not inspect worktree %s; restore access or merge by hand", strconv.QuoteToASCII(worktree)))
	}
	if len(status) != 0 {
		return fixCheckout(fmt.Sprintf("worktree %s has staged or unstaged changes; make it clean or merge by hand", strconv.QuoteToASCII(worktree)))
	}
	return nil
}

func checkReviewCheckoutPaths(ctx context.Context, git, worktree, expected, candidate string) error {
	changes, err := reviewChanges(ctx, git, worktree, expected, candidate)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	files, err := gitCommand(ctx, git, worktree, "", "ls-files", "-z", "--others").Output()
	if err != nil {
		return fixCheckout("could not inspect untracked and ignored files in the host worktree")
	}
	untracked := make(map[string]bool)
	directories := make(map[string]string)
	for record := range bytes.SplitSeq(files, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		path := strings.TrimSuffix(string(record), "/")
		untracked[path] = true
		for dir := filepath.Dir(path); dir != "."; dir = filepath.Dir(dir) {
			if _, exists := directories[dir]; exists {
				break
			}
			directories[dir] = path
		}
	}
	for _, change := range changes {
		if change.Status == "D" {
			continue
		}
		path := string(change.Path)
		if blocking := directories[path]; blocking != "" {
			return fixCheckout(fmt.Sprintf("untracked or ignored file %s is in the way; move it or merge by hand", strconv.QuoteToASCII(blocking)))
		}
		for name := path; name != "."; name = filepath.Dir(name) {
			if untracked[name] {
				return fixCheckout(fmt.Sprintf("untracked or ignored file %s is in the way; move it or merge by hand", strconv.QuoteToASCII(name)))
			}
		}
	}
	return nil
}
