// Package gitrelay contains host-side Git relay checks.
package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

type checkInspectionKey struct{}

var errInspectionOutput = errors.New("Git check inspection exceeded its output limit")

type inspectionBudget struct {
	outputLeft int
}

type boundedInspection struct {
	data     bytes.Buffer
	budget   *inspectionBudget
	exceeded bool
}

func (buffer *boundedInspection) Write(data []byte) (int, error) {
	if len(data) > buffer.budget.outputLeft {
		buffer.exceeded = true
		buffer.budget.outputLeft = 0
		return 0, errInspectionOutput
	}
	buffer.budget.outputLeft -= len(data)
	return buffer.data.Write(data)
}

func atOrBelow(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

// Violation identifies a changed path that is refused or requires host review.
// Paths can contain arbitrary Git filename bytes; callers must quote them when
// displaying them in human-readable diagnostics.
type Violation struct {
	Path  string
	Class pathpolicy.PathClass
}

// CommitComparison records the selected comparison for a newly introduced
// commit. Parent is empty for a root commit.
type CommitComparison struct {
	Commit     string
	Parent     string
	Violations []Violation
	merge      bool
	approved   bool
}

func (comparison CommitComparison) parentDescription() string {
	if comparison.merge {
		return " relative to parent " + comparison.Parent
	}
	return ""
}

// HistoryResult retains the comparison for every inspected commit, including
// comparisons without violations.
type HistoryResult []CommitComparison

type historyOutcome int

// Lower outcomes are preferred when choosing a merge parent. Any path with
// a worse outcome raises the outcome of the entire comparison.
const (
	historyAccepted historyOutcome = iota
	historyReviewRequired
	historyRefused
)

func pathOutcome(class pathpolicy.PathClass, approved bool) historyOutcome {
	switch class.Publication() {
	case pathpolicy.PublicationAllowed:
		return historyAccepted
	case pathpolicy.PublicationNeedsApproval:
		if approved {
			return historyAccepted
		}
		return historyReviewRequired
	default:
		return historyRefused
	}
}

func (history HistoryResult) withOutcome(outcome historyOutcome) HistoryResult {
	var matches HistoryResult
	for _, comparison := range history {
		var violations []Violation
		for _, violation := range comparison.Violations {
			if pathOutcome(violation.Class, false) == outcome {
				violations = append(violations, violation)
			}
		}
		if len(violations) != 0 {
			comparison.Violations = violations
			matches = append(matches, comparison)
		}
	}
	return matches
}

func (history HistoryResult) refused() HistoryResult {
	return slices.DeleteFunc(slices.Clone(history), func(comparison CommitComparison) bool {
		return len(comparison.Violations) == 0
	})
}

func validObjectID(id string) bool {
	if len(id) != 40 && len(id) != 64 {
		return false
	}
	for _, c := range id {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// Inherited Git context, replace objects and transports must not affect the
// host-owned bare repository. Never send Git diagnostics to a client.
func localGitCommand(ctx context.Context, git, repository string, args ...string) *relayCommand {
	return gitCommand(ctx, git, repository, "", append([]string{"--no-replace-objects", "--git-dir=" + repository}, args...)...)
}

func localGit(ctx context.Context, git, repository, input string, args ...string) ([]byte, error) {
	return inspectGitOutput(ctx, localGitCommand(ctx, git, repository, args...), input, args[0])
}

func writeLocalGit(ctx context.Context, git, repository, input string, args ...string) ([]byte, error) {
	cmd := localGitCommand(ctx, git, repository, args...)
	cmd.Stdin = strings.NewReader(input)
	var output bytes.Buffer
	cmd.Stdout = &output
	if err := cmd.runWrite(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, writeFailure("could not write Git history ("+args[0]+")", err)
	}
	return output.Bytes(), nil
}

func inspectGitOutput(ctx context.Context, cmd *relayCommand, input, operation string) ([]byte, error) {
	cmd.Stdin = strings.NewReader(input)
	var output []byte
	var err error
	if budget, ok := ctx.Value(checkInspectionKey{}).(*inspectionBudget); ok {
		buffer := boundedInspection{budget: budget}
		cmd.Stdout = &buffer
		err = cmd.Run()
		// Git may exit on a broken pipe, masking the writer's error.
		if buffer.exceeded {
			return nil, errInspectionOutput
		}
		output = buffer.data.Bytes()
	} else {
		output, err = cmd.Output()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not inspect Git history (%s)", operation)
	}
	return output, nil
}

// CheckHistory inspects every commit newly reachable from proposed and selects
// its best complete comparison using approvals for this policy. Ties use Git
// parent order.
// A root commit is compared with the empty tree. Destination contains
// only the commit tips already reachable at this particular destination. It is
// deliberately explicit: refs in other repositories, or unchecked refs in the
// same object store, must not exempt history from inspection.
//
// Both git and repository are absolute, host-selected paths. The repository
// must be a complete, private, jailbox-owned bare repository, never the sandbox
// clone. Object IDs must resolve to commits; ref deletion and non-commit tags
// are outside this check. An error means the check did not complete and must
// not be treated as approval.
func CheckHistory(ctx context.Context, git, repository, proposed string, destination []string, policy pathpolicy.PathPolicy, approvals approvalIndex) (HistoryResult, error) {
	return newHistoryCheck(ctx, git, repository, policy, approvals).check(proposed, destination)
}

// A check owns one fixed object view and policy. Only the revision walk
// depends on the branch and its destination.
type historyCheck struct {
	ctx             context.Context
	git, repository string
	classifier      pathpolicy.Classifier
	covered         approvedComparisons
	comparisons     map[reviewComparison]comparisonResult
}

type comparisonResult struct {
	violations []Violation
	outcome    historyOutcome
}

func newHistoryCheck(ctx context.Context, git, repository string, policy pathpolicy.PathPolicy, approvals approvalIndex) *historyCheck {
	classifier := policy.Classifier()
	var covered approvedComparisons
	if len(approvals) != 0 {
		covered = approvals[policy.Identity()]
	}
	return &historyCheck{ctx: ctx, git: git, repository: repository, classifier: classifier, covered: covered, comparisons: make(map[reviewComparison]comparisonResult)}
}

func (c *historyCheck) check(proposed string, destination []string) (HistoryResult, error) {
	ctx, git, repository := c.ctx, c.git, c.repository
	if !filepath.IsAbs(git) || !filepath.IsAbs(repository) || !validObjectID(proposed) {
		return nil, errors.New("invalid Git history inspection input")
	}
	if err := requireBareRepository(ctx, git, repository); err != nil {
		return nil, err
	}
	shallow, err := localGit(ctx, git, repository, "", "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if string(shallow) != "false\n" {
		return nil, errors.New("cannot check incomplete Git history")
	}
	commits, err := historyRevisions(ctx, git, repository, []string{proposed}, destination, "--parents")
	if err != nil {
		return nil, err
	}
	var history HistoryResult
	for record := range strings.Lines(string(commits)) {
		line, complete := strings.CutSuffix(record, "\n")
		ids := strings.Split(line, " ")
		if !complete {
			return nil, errors.New("invalid Git commit enumeration")
		}
		for _, id := range ids {
			if !validObjectID(id) || len(id) != len(proposed) {
				return nil, errors.New("invalid Git commit enumeration")
			}
		}
		commit, parents := ids[0], ids[1:]
		merge := len(parents) > 1
		if len(parents) == 0 {
			parents = []string{""}
		}
		var best CommitComparison
		bestOutcome := historyRefused
		for i, parent := range parents {
			pair := reviewComparison{Commit: commit, Parent: parent}
			_, approved := c.covered[pair]
			result, ok := c.comparisons[pair]
			if !ok {
				violations, outcome, err := compareCommit(ctx, git, repository, pair, c.classifier, approved)
				if err != nil {
					return nil, err
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				result = comparisonResult{violations, outcome}
				c.comparisons[pair] = result
			}
			if i == 0 || result.outcome < bestOutcome {
				best = CommitComparison{Commit: commit, Parent: parent, Violations: result.violations, merge: merge, approved: approved}
				bestOutcome = result.outcome
			}
		}
		best.Violations = slices.Clone(best.Violations)
		history = append(history, best)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return history, nil
}

// historyRevisions partitions explicitly selected history without consulting
// refs or replace objects from the repository holding the proposed commits.
func historyRevisions(ctx context.Context, git, repository string, include, exclude []string, flags ...string) ([]byte, error) {
	if len(include) == 0 {
		return nil, errors.New("missing proposed commit ID")
	}
	var revisions strings.Builder
	for _, id := range include {
		if !validObjectID(id) || len(id) != len(include[0]) {
			return nil, errors.New("invalid proposed commit ID")
		}
		revisions.WriteString(id + "^{commit}\n")
	}
	for _, id := range exclude {
		if !validObjectID(id) || len(id) != len(include[0]) {
			return nil, errors.New("invalid destination commit ID")
		}
		revisions.WriteString("^" + id + "^{commit}\n")
	}
	args := append([]string{"rev-list", "--stdin"}, flags...)
	return localGit(ctx, git, repository, revisions.String(), args...)
}

// commitDiffArgs gives both policy inspection and rendering the same
// pathname and parent comparison. Each caller chooses its output format.
func (pair reviewComparison) commitDiffArgs(format ...string) []string {
	args := []string{"diff-tree", "--root", "-r", "--no-commit-id", "-z",
		"--no-renames", "--no-ext-diff", "--no-textconv", "--ignore-submodules=none"}
	args = append(args, format...)
	if pair.Parent != "" {
		args = append(args, pair.Parent)
	}
	return append(args, pair.Commit, "--")
}

func compareCommit(ctx context.Context, git, repository string, pair reviewComparison, classifier pathpolicy.Classifier, approved bool) ([]Violation, historyOutcome, error) {
	paths, err := localGit(ctx, git, repository, "", pair.commitDiffArgs("--name-only")...)
	if err != nil {
		return nil, historyRefused, err
	}
	if len(paths) == 0 {
		return nil, historyAccepted, nil
	}
	if paths[len(paths)-1] != 0 {
		return nil, historyRefused, errors.New("invalid Git path enumeration")
	}
	var violations []Violation
	outcome := historyAccepted
	for pathBytes := range bytes.SplitSeq(paths[:len(paths)-1], []byte{0}) {
		path := string(pathBytes)
		if !pathpolicy.ValidPath(path) {
			return nil, historyRefused, errors.New("invalid Git changed path")
		}
		class := classifier.Classify(path)
		if finding := pathOutcome(class, approved); finding != historyAccepted {
			violations = append(violations, Violation{Path: path, Class: class})
			outcome = max(outcome, finding)
		}
	}
	slices.SortFunc(violations, func(a, b Violation) int { return strings.Compare(a.Path, b.Path) })
	return slices.Compact(violations), outcome, nil
}
