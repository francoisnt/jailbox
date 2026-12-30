package gitrelay

import (
	"context"
	"fmt"
	"io"
)

type reviewAgain string

func (r reviewAgain) Error() string { return string(r) }

func (project reviewProject) apply(ctx context.Context, request ReviewRequest, diagnostics io.Writer) error {
	admission, err := BeginTransfer(ctx, project.relayDir)
	if err != nil {
		return reviewAgain("Git relay state is unavailable; launch the sandbox with the Git relay")
	}
	defer admission.Close()
	state, m, err := openHostReview(ctx, project.relayDir, project.root)
	if err != nil {
		return reviewAgain(err.Error())
	}
	candidate := request.Candidate
	if !validObjectID(candidate) || len(candidate) != len(m.Commit) {
		return reviewAgain("the candidate commit ID is invalid")
	}
	// A relay-off launch must be able to drain admitted reviews. Refuse
	// pending approvals for that generation before waiting on another review.
	if _, err := reviewSandboxState(m); err != nil {
		if state.hasApproval(request) {
			return nil
		}
		return reviewAgain(err.Error())
	}
	lock, err := state.CacheLock(ctx, ServedCache, "", reviewLockNotice(diagnostics))
	if err != nil {
		return err
	}
	defer lock.Close()
	ctx = superviseTransfers(ctx, lock)
	if state.hasApproval(request) {
		return nil
	}

	// A relay-off launch publishes its generation before draining admissions.
	// Recheck it before using the host repository.
	if _, err := reviewSandboxState(m); err != nil {
		return reviewAgain(err.Error())
	}
	if err := state.checkOtherReviewWorktrees(ctx, m); err != nil {
		return reviewAgain(err.Error())
	}
	git, retained := string(m.Git), state.retainedReviews()
	if missing, err := needsRepository(ctx, git, retained); err != nil {
		return err
	} else if missing {
		return reviewAgain("the reviewed candidate is unavailable")
	}
	review, err := loadReview(ctx, git, retained, request)
	if err != nil {
		return reviewAgain(err.Error())
	}
	if review.Policy != m.policy().Identity() {
		return reviewAgain("the relay path policy has changed")
	}
	// Check the retained graph independently of host and mirror objects.
	if err := verifyRetainedObjects(ctx, git, retained, candidate); err != nil {
		return reviewAgain("the reviewed candidate's objects are missing or damaged")
	}
	state.warnReviewMovement(ctx, m, retained, request.Branch, candidate, diagnostics)
	if err := state.verifyReviewHistory(ctx, m, candidate, review.Comparisons); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return state.saveApproval(reviewApproval{
		reviewSelection: review.reviewSelection, Branch: review.Branch, Candidate: candidate, Token: request.Token,
	})
}

func (state StateLayout) verifyReviewHistory(ctx context.Context, m LaunchManifest, candidate string, shown []reviewComparison) error {
	mirrors, release, err := state.pinMirrorObjects(ctx, m)
	if err != nil {
		return err
	}
	defer release()
	git := string(m.Git)
	trusted, objects, err := trustedReviewHistory(ctx, git, string(m.Project), string(m.Review), mirrors)
	if err != nil {
		return err
	}
	history, err := CheckHistory(withObjectDirectories(ctx, objects), git, state.retainedReviews(), candidate, trusted, m.policy(), state.approvals(len(m.Commit)))
	if err != nil {
		return reviewAgain("the reviewed history could not be verified")
	}
	reviewed := make(map[string]bool, len(shown))
	for _, comparison := range shown {
		reviewed[comparison.Commit] = true
	}
	// Any newly exposed commit absent from the prepared comparisons was
	// skipped during review. It still needs its own trust or approval.
	for _, comparison := range history {
		if !reviewed[comparison.Commit] && (!comparison.approved || len(comparison.Violations) != 0) {
			return reviewAgain("base commit " + comparison.Commit + " is no longer trusted or approved")
		}
	}
	return nil
}

func (state StateLayout) warnReviewMovement(ctx context.Context, m LaunchManifest, repository, branch, candidate string, diagnostics io.Writer) {
	ref := "refs/heads/" + branch
	running, err := reviewSandboxRunning(m)
	if err == nil && running {
		_, tip, err := sandboxReviewTip(ctx, m, repository, ref)
		if err != nil || tip != candidate {
			fmt.Fprintf(diagnostics, "jailbox: the sandbox branch changed or could not be checked; approving the reviewed commit %s.\n", candidate)
		}
		return
	}
	incoming, err := state.CachePath(IncomingCache, "")
	if err != nil || !completeBranchSnapshot(incoming) {
		return
	}
	tips, err := branchTips(ctx, string(m.Git), incoming)
	if err == nil && tips[ref] != candidate {
		fmt.Fprintf(diagnostics, "jailbox: the last sandbox snapshot has changed; approving the reviewed commit %s.\n", candidate)
	}
}
