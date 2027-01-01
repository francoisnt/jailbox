package gitrelay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

type reviewProject struct {
	relayDir string
	root     string
}

func openHostReview(ctx context.Context, relayDir, project string) (StateLayout, LaunchManifest, error) {
	state, err := OpenStateLayout(relayDir)
	if err != nil {
		return state, LaunchManifest{}, errors.New("Git relay state is unavailable; launch the sandbox")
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

func sandboxReviewRef(ctx context.Context, m LaunchManifest, branch string) (string, error) {
	ref := "refs/heads/" + branch
	if branch == "" || strings.HasPrefix(branch, "-") || branch == "HEAD" ||
		gitCommand(ctx, string(m.Git), string(m.Project), "", "check-ref-format", ref).Run() != nil {
		return "", fmt.Errorf("invalid sandbox branch name %s", strconv.QuoteToASCII(branch))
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
	if err := state.checkProject(m); err != nil {
		return err
	}
	ctx = superviseTransfers(ctx, lock)
	mirror, err := state.CachePath(MirrorCache, name)
	if err != nil {
		return err
	}
	if err := state.ensureActiveMirror(ctx, m, name, mirror); err != nil {
		return err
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

func sandboxReviewTip(ctx context.Context, m LaunchManifest, repository, name string) (ref, id string, err error) {
	url, err := sandboxReviewURL(m)
	if err != nil {
		return "", "", err
	}
	output, err := gitCommand(ctx, string(m.Git), repository, "ext", "-c", "protocol.ext.allow=always",
		"ls-remote", "--symref", "--", url, name).Output()
	if err != nil {
		return "", "", errors.New("cannot reach the sandbox for review; check that it is running")
	}
	if name != "HEAD" {
		ref = name
	}
	for line := range strings.Lines(string(output)) {
		left, reported, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "\t")
		if !ok || reported != name {
			continue
		}
		if branch, ok := strings.CutPrefix(left, "ref: refs/heads/"); name == "HEAD" && ok && branch != "" {
			ref = "refs/heads/" + branch
		}
		if len(left) == len(m.Commit) && validObjectID(left) {
			id = left
		}
	}
	if name == "HEAD" && (ref == "" || id == "") {
		return "", "", errors.New("the sandbox has no checked-out named branch with a commit; name a sandbox branch explicitly or switch from detached HEAD")
	}
	return ref, id, nil
}

func (project reviewProject) prepare(ctx context.Context, branch string, diagnostics io.Writer) (reviewprotocol.Prepared, error) {
	var prepared reviewprotocol.Prepared
	admission, err := BeginTransfer(ctx, project.relayDir)
	if err != nil {
		return prepared, errors.New("Git relay state is unavailable; launch the sandbox")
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
	if err := state.checkReviewWorktrees(ctx, m); err != nil {
		return prepared, err
	}
	ref := ""
	if branch != "" {
		ref, err = sandboxReviewRef(ctx, m, branch)
		if err != nil {
			return prepared, err
		}
	}
	if err := m.loadSession(); err != nil {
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
	if err := state.checkProject(m); err != nil {
		return reviewprotocol.Prepared{}, err
	}
	return state.prepareCheckedReview(superviseTransfers(ctx, lock), m, ref, diagnostics)
}

func (state StateLayout) prepareCheckedReview(ctx context.Context, m LaunchManifest, ref string, diagnostics io.Writer) (reviewprotocol.Prepared, error) {
	var prepared reviewprotocol.Prepared
	git := string(m.Git)
	if err := state.ensureCache(ctx, git, m.checkout(), IncomingCache, ""); err != nil {
		return prepared, err
	}
	incoming, err := state.CachePath(IncomingCache, "")
	if err != nil {
		return prepared, err
	}
	retained := state.retainedReviews()
	if err := state.pruneReviews(ctx, m, time.Now(), diagnostics); err != nil {
		return prepared, err
	}
	defer maintainPinnedCache(ctx, git, incoming, diagnostics)
	defer maintainCache(ctx, git, retained, diagnostics)
	if err := state.refreshReviewIncoming(ctx, m, incoming); err != nil {
		return prepared, err
	}
	tips, err := branchTips(ctx, git, incoming)
	if err != nil {
		return prepared, err
	}
	var candidate string
	if ref == "" {
		ref, candidate, err = sandboxReviewTip(ctx, m, incoming, "HEAD")
		if err != nil {
			return prepared, err
		}
		if tips[ref] != candidate {
			return prepared, errors.New("the sandbox branch moved during preparation; run review again")
		}
	} else {
		candidate = tips[ref]
		if candidate == "" {
			return prepared, fmt.Errorf("sandbox branch %s does not exist", strconv.QuoteToASCII(strings.TrimPrefix(ref, "refs/heads/")))
		}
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
	policy := m.policy()
	inspect := withObjectDirectories(ctx, objects)
	history, err := CheckHistory(inspect, git, incoming, candidate, trusted, policy, state.approvals(len(m.Commit)))
	if err != nil {
		return prepared, err
	}
	branch := strings.TrimPrefix(ref, "refs/heads/")
	if refused := history.withOutcome(historyRefused); len(refused) != 0 {
		return prepared, fmt.Errorf("sandbox branch %s was refused: %s", strconv.QuoteToASCII(branch), protectionReason(refused))
	}

	history = slices.DeleteFunc(history, func(comparison CommitComparison) bool { return comparison.approved })
	prepared = reviewprotocol.Prepared{
		Branch: []byte(branch), Candidate: candidate, Remote: state.usableReviewRemote(ctx, m, diagnostics),
	}
	if err := describeReview(inspect, git, incoming, policy, history, &prepared); err != nil {
		return prepared, err
	}
	release()
	repos := repositoryCopy{git: git, source: incoming, destination: retained}
	if err := repos.copyReviewObjects(ctx, candidate); err != nil {
		return prepared, err
	}
	selection := reviewSelection{Policy: policy.Identity(), Comparisons: make([]reviewComparison, 0, len(history))}
	for _, comparison := range history {
		selection.Comparisons = append(selection.Comparisons, reviewComparison{Commit: comparison.Commit, Parent: comparison.Parent})
	}
	prepared.Token, err = saveReview(ctx, git, retained, prepared, selection, time.Now())
	return prepared, err
}

func (state StateLayout) usableReviewRemote(ctx context.Context, m LaunchManifest, diagnostics io.Writer) []byte {
	receipt, err := state.ReadReviewReceipt()
	if err != nil || receipt == nil || string(receipt.Project) != string(m.Project) {
		fmt.Fprintln(diagnostics, "jailbox: no usable review remote registration for this checkout.")
		return []byte{}
	}
	git, project, remote := string(m.Git), string(m.Project), receipt.Remote()
	owned, err := ownsRemote(ctx, git, project, remote)
	if err != nil || !owned {
		fmt.Fprintln(diagnostics, "jailbox: the registered review remote is missing or its Git settings have changed.")
		return []byte{}
	}
	url, err := registrationGit(ctx, git, project, "remote", "get-url", "--", remote.Name).Output()
	if err != nil || string(url) != remote.Address+"\n" {
		fmt.Fprintln(diagnostics, "jailbox: Git's effective review remote address does not match the registration.")
		return []byte{}
	}
	if _, err := exec.LookPath("git-remote-jailbox"); err != nil {
		fmt.Fprintln(diagnostics, "jailbox: git-remote-jailbox is missing from PATH.")
		return []byte{}
	}
	return []byte(remote.Name)
}
