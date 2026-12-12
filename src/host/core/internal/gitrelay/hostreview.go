package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
	"golang.org/x/sys/unix"
)

type reviewProject struct {
	relayDir string
	root     string
}

func openHostReview(ctx context.Context, relayDir, project string) (StateLayout, LaunchManifest, error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return state, LaunchManifest{}, errors.New("Git relay state is unavailable; launch the sandbox with the Git relay")
	}
	m, err := state.readManifest()
	if err != nil {
		return state, m, err
	}
	root, err := filepath.EvalSymlinks(project)
	git := string(m.Git)
	if err != nil || root != string(m.Project) || atOrBelow(state.root, root) ||
		atOrBelow(root, state.root) || atOrBelow(git, root) || atOrBelow(git, state.root) {
		return state, m, errors.New("Git review belongs to a different host project")
	}
	return state, m, ctx.Err()
}

func hostReviewRef(ctx context.Context, m LaunchManifest, branch string) (string, error) {
	ref := "refs/heads/" + branch
	if branch == "" || strings.HasPrefix(branch, "-") || branch == "HEAD" ||
		gitCommand(ctx, string(m.Git), string(m.Project), "", "check-ref-format", ref).Run() != nil {
		return "", fmt.Errorf("invalid host branch name %s", strconv.QuoteToASCII(branch))
	}
	return ref, nil
}

func (state StateLayout) refreshReviewMirrors(ctx context.Context, m LaunchManifest, diagnostics io.Writer) error {
	for _, name := range toStrings(m.Remotes) {
		if err := state.refreshReviewMirror(ctx, m, name, diagnostics); err != nil {
			return err
		}
	}
	return nil
}

func (state StateLayout) refreshReviewMirror(ctx context.Context, m LaunchManifest, name string, diagnostics io.Writer) error {
	lock, err := state.CacheLock(ctx, MirrorCache, name, nil)
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx = superviseTransfers(ctx, lock)
	mirror, err := state.CachePath(MirrorCache, name)
	if err != nil {
		return err
	}
	if requireBareRepository(ctx, string(m.Git), mirror) != nil {
		if err := state.recoverMirror(ctx, m, name, mirror); err != nil {
			return err
		}
	}
	up, err := newUpstream(ctx, m, state.hooksPath(), mirror, name, os.Environ())
	if err != nil {
		return err
	}
	fetchURL, _, _, err := up.addresses(ctx, m, false)
	if err != nil {
		return err
	}
	err = state.refreshMirror(ctx, m, up, mirror, fetchURL, "")
	var failed upstreamFetchFailed
	if errors.As(err, &failed) && ctx.Err() == nil {
		// A local fetch failure (for example a ref lock) must not become
		// permission to use stale upstream history.
		pinned, alias, config, pinErr := up.exactTarget(ctx, fetchURL)
		if pinErr != nil {
			return pinErr
		}
		if _, _, reachErr := pinned.listRemote(ctx, alias, true, config); reachErr != nil {
			err = reachErr
		}
	}
	var unavailable upstreamUnavailable
	if errors.As(err, &unavailable) && ctx.Err() == nil {
		view, err := readMirrorView(mirror)
		if err != nil {
			return err
		}
		if view == nil {
			fmt.Fprintf(diagnostics, "jailbox: host remote %s is unavailable and has no previous relay copy.\n", strconv.QuoteToASCII(name))
		} else {
			fmt.Fprintf(diagnostics, "jailbox: host remote %s is unavailable; using its last relay copy.\n", strconv.QuoteToASCII(name))
		}
		return nil
	}
	if err == nil {
		maintainPinnedCache(ctx, string(m.Git), mirror, diagnostics)
	}
	return err
}

func sandboxReviewHead(ctx context.Context, m LaunchManifest, repository string) (ref, id string, err error) {
	url, err := sandboxReviewURL(m)
	if err != nil {
		return "", "", err
	}
	output, err := gitCommand(ctx, string(m.Git), repository, "ext", "-c", "protocol.ext.allow=always",
		"ls-remote", "--symref", "--", url, "HEAD").Output()
	if err != nil {
		return "", "", errors.New("cannot reach the sandbox for review; check that it is running")
	}
	for line := range strings.Lines(string(output)) {
		left, name, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok || name != "HEAD" {
			continue
		}
		if branch, ok := strings.CutPrefix(left, "ref: refs/heads/"); ok && branch != "" {
			ref = "refs/heads/" + branch
		}
		if len(left) == len(m.Commit) && validObjectID(left) {
			id = left
		}
	}
	if ref == "" || id == "" {
		return "", "", errors.New("the sandbox has no checked-out named branch with a commit; switch from detached HEAD or commit the branch first")
	}
	return ref, id, nil
}

func (project reviewProject) prepare(ctx context.Context, branch string, diagnostics io.Writer) (reviewprotocol.Prepared, error) {
	var prepared reviewprotocol.Prepared
	admission, err := BeginTransfer(ctx, project.relayDir)
	if err != nil {
		return prepared, errors.New("Git relay state is unavailable; launch the sandbox with the Git relay")
	}
	defer admission.Close()
	state, m, err := openHostReview(ctx, project.relayDir, project.root)
	if err != nil {
		return prepared, err
	}
	running, err := reviewSandboxState(m)
	if err != nil {
		return prepared, err
	}
	if !running {
		return prepared, errors.New("sandbox is stopped or the Git relay is inactive; launch it to prepare a review")
	}
	if err := state.checkOtherReviewWorktrees(ctx, m); err != nil {
		return prepared, err
	}
	target, err := hostReviewRef(ctx, m, branch)
	if err != nil {
		return prepared, err
	}
	if err := state.refreshReviewMirrors(ctx, m, diagnostics); err != nil {
		return prepared, err
	}
	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		return prepared, err
	}
	defer lock.Close()
	return state.prepareCheckedReview(superviseTransfers(ctx, lock), m, branch, target, diagnostics)
}

func (state StateLayout) prepareCheckedReview(ctx context.Context, m LaunchManifest, branch, target string, diagnostics io.Writer) (reviewprotocol.Prepared, error) {
	var prepared reviewprotocol.Prepared
	git := string(m.Git)
	incoming, served, err := state.reviewRepositories(ctx, m)
	if err != nil {
		return prepared, err
	}
	retained := state.retainedReviews()
	if err := state.pruneReviews(ctx, m, time.Now(), diagnostics); err != nil {
		return prepared, err
	}
	defer maintainPinnedCache(ctx, git, incoming, diagnostics)
	defer maintainCache(ctx, git, served, diagnostics)
	defer maintainCache(ctx, git, retained, diagnostics)
	if err := state.refreshReviewIncoming(ctx, m, incoming); err != nil {
		return prepared, err
	}
	ref, candidate, err := sandboxReviewHead(ctx, m, incoming)
	if err != nil {
		return prepared, err
	}
	tips, err := branchTips(ctx, git, incoming)
	if err != nil {
		return prepared, err
	}
	if tips[ref] != candidate {
		return prepared, errors.New("the sandbox branch moved during preparation; run review again")
	}
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return prepared, err
	}
	defer release()
	trusted, objects, err := trustedReviewHistory(ctx, git, string(m.Project), string(m.Review), mirrors)
	if err != nil {
		return prepared, err
	}
	var history HistoryResult
	observe := func(checkedRef string, result HistoryResult) {
		if checkedRef == ref {
			history = result
		}
	}
	if _, err := state.publishReviewSnapshot(ctx, m, incoming, served, trusted, objects, nil, observe); err != nil {
		return prepared, err
	}
	if refused := history.withOutcome(ReviewFetch, historyRefused); len(refused) != 0 {
		return prepared, fmt.Errorf("sandbox branch %s was refused: %s", strconv.QuoteToASCII(strings.TrimPrefix(ref, "refs/heads/")), protectionReason(refused))
	}

	expected, err := hostBranchCommit(ctx, string(m.Git), string(m.Project), target)
	if err != nil {
		return prepared, err
	}
	checkout, err := state.checkoutForReview(ctx, git, string(m.Project), target)
	if err != nil {
		return prepared, err
	}
	prepared = reviewprotocol.Prepared{
		Branch: []byte(branch), SandboxBranch: []byte(strings.TrimPrefix(ref, "refs/heads/")),
		Candidate: candidate, Expected: expected, Checkout: []byte(checkout),
	}
	inspect := withObjectDirectories(ctx, objects)
	bases, err := reviewBases(inspect, git, served, candidate, trusted, history)
	if err != nil {
		return prepared, err
	}
	if err := describeReview(inspect, git, served, m.policy(), history, &prepared); err != nil {
		return prepared, err
	}
	release()
	if err := copyReviewObjects(ctx, git, served, retained, candidate); err != nil {
		return prepared, err
	}
	prepared.Token, err = saveReview(ctx, git, retained, prepared, bases, time.Now())
	return prepared, err
}

func reviewBases(ctx context.Context, git, repository, candidate string, trusted []string, history HistoryResult) ([]string, error) {
	if len(history) == 0 {
		return []string{candidate}, nil
	}
	boundary, err := historyRevisions(ctx, git, repository, []string{candidate}, trusted, "--boundary")
	if err != nil {
		return nil, err
	}
	var bases []string
	for line := range strings.Lines(string(boundary)) {
		if id, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "-"); ok {
			bases = append(bases, id)
		}
	}
	return bases, nil
}

func (state StateLayout) reviewApplyLock(ctx context.Context) (*os.File, error) {
	return acquireLock(ctx, filepath.Join(state.root, "review-apply.lock"), unix.LOCK_EX, nil, nil)
}
