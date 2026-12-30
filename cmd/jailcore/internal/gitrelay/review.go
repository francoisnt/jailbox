package gitrelay

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// RejectedBranch reports why a branch is excluded from the checked review
// repository. No branch path or commit data is interpreted as shell input.
type RejectedBranch struct {
	Ref         string
	Comparisons HistoryResult
}

func branchTips(ctx context.Context, git, repository string) (map[string]string, error) {
	if err := requireBareRepository(ctx, git, repository); err != nil {
		return nil, err
	}
	output, err := localGit(ctx, git, repository, "", "for-each-ref", "--format=%(refname)%00%(objectname)%00%(symref)")
	if err != nil {
		return nil, err
	}
	tips := make(map[string]string)
	for _, line := range strings.Split(strings.TrimSuffix(string(output), "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\x00")
		if len(fields) != 3 || !strings.HasPrefix(fields[0], "refs/heads/") ||
			!validObjectID(fields[1]) || fields[2] != "" {
			return nil, errors.New("unexpected ref in Git review repository")
		}
		tips[fields[0]] = fields[1]
	}
	return tips, nil
}

func (state StateLayout) reviewRepositories(ctx context.Context, m LaunchManifest) (incoming, served string, err error) {
	for _, kind := range []CacheKind{IncomingCache, ServedCache} {
		if err := state.ensureCache(ctx, string(m.Git), m.checkout(), kind, ""); err != nil {
			return "", "", err
		}
	}
	incoming, _ = state.CachePath(IncomingCache, "")
	served, _ = state.CachePath(ServedCache, "")
	return incoming, served, nil
}

func (state StateLayout) publishReviewSnapshot(ctx context.Context, m LaunchManifest, incoming, served string,
	trusted, objects []string) ([]RejectedBranch, error) {
	git := string(m.Git)
	approvals := state.approvals(len(m.Commit))
	publish := func() ([]RejectedBranch, error) {
		return PublishCheckedBranches(ctx, git, incoming, served, trusted, objects, m.policy(), approvals)
	}
	refused, err := publish()
	if err == nil {
		return refused, nil
	}
	broken, inspectErr := brokenHistory(ctx, git, served)
	if inspectErr != nil {
		return nil, inspectErr
	}
	if !broken {
		return refused, err
	}
	if err := state.ReplaceDamagedCache(ctx, git, m.checkout(), ServedCache, ""); err != nil {
		return nil, err
	}
	return publish()
}

func sortedRefs(tips map[string]string) []string {
	var refs []string
	for ref := range tips {
		refs = append(refs, ref)
	}
	sort.Strings(refs)
	return refs
}

// PublishCheckedBranches checks a complete incoming branch snapshot before
// copying any objects. It copies only approved commit tips into a separate
// private served repository, then replaces its refs.
// Existing destination history must be supplied explicitly from trusted state.
// Any extra object directories are used only for inspection. Previously
// checked objects may remain in served
// after a ref is pruned, but unchecked incoming objects are never copied.
// The caller owns both repositories and holds the project review lock for
// the entire operation, including the incoming refresh and any subsequent
// read of served. Neither repository may be the sandbox working copy.
func PublishCheckedBranches(ctx context.Context, git, incoming, served string, destination, objects []string, policy pathpolicy.PathPolicy, approvals approvalIndex) ([]RejectedBranch, error) {
	if !filepath.IsAbs(git) || !filepath.IsAbs(incoming) || !filepath.IsAbs(served) {
		return nil, errors.New("invalid Git review repository paths")
	}
	var err error
	incoming, err = filepath.EvalSymlinks(incoming)
	if err != nil {
		return nil, errors.New("cannot resolve incoming Git review repository")
	}
	served, err = filepath.EvalSymlinks(served)
	if err != nil {
		return nil, errors.New("cannot resolve served Git review repository")
	}
	if atOrBelow(incoming, served) || atOrBelow(served, incoming) {
		return nil, errors.New("Git review repositories must have independent storage")
	}
	branches, err := branchTips(ctx, git, incoming)
	if err != nil {
		return nil, err
	}
	previous, err := branchTips(ctx, git, served)
	if err != nil {
		return nil, err
	}
	approved := make(map[string]string)
	var rejected []RejectedBranch
	historyContext := withObjectDirectories(ctx, objects)
	for _, ref := range sortedRefs(branches) {
		tip := branches[ref]
		history, err := CheckHistory(historyContext, git, incoming, tip, destination, policy, approvals)
		if err != nil {
			return nil, err
		}
		if refused := history.refused(); len(refused) != 0 {
			rejected = append(rejected, RejectedBranch{Ref: ref, Comparisons: refused})
			continue
		}
		approved[ref] = tip
	}
	if len(approved) > 0 {
		var wants strings.Builder
		for _, ref := range sortedRefs(approved) {
			// No destination refspec: the object transfer cannot publish a
			// branch. Use the checked object ID, never a moving source ref.
			wants.WriteString(approved[ref] + "\n")
		}
		fetch := gitCommand(ctx, git, served, "file", "--no-replace-objects", "fetch", "--atomic", "--no-tags",
			"--no-auto-gc", "--no-write-fetch-head", "--stdin", "--", incoming)
		fetch.Stdin = strings.NewReader(wants.String())
		if err := fetch.runWrite(); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, writeFailure("could not copy checked Git review history", err)
		}
	}
	var updates, deletions strings.Builder
	for _, ref := range sortedRefs(approved) {
		tip := approved[ref]
		old, exists := previous[ref]
		if !exists {
			old = strings.Repeat("0", len(tip))
		}
		if tip != old {
			updates.WriteString("update " + ref + " " + tip + " " + old + "\n")
		}
	}
	for _, ref := range sortedRefs(previous) {
		if _, keep := approved[ref]; !keep {
			deletions.WriteString("delete " + ref + " " + previous[ref] + "\n")
		}
	}
	// Free conflicting names before creating their replacements. Every
	// upload-pack requires a successful publication under this same lock,
	// so even after a crash the next reader first repairs any missing refs.
	for _, changes := range []string{deletions.String(), updates.String()} {
		if changes != "" {
			if _, err := writeLocalGit(ctx, git, served, changes, "update-ref", "--stdin"); err != nil {
				return nil, err
			}
		}
	}
	return rejected, nil
}
