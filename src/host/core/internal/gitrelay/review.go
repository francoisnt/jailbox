package gitrelay

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

const checkedMarker = "jailbox-checked"

// The marker is published only after a complete checked ref transaction.
// An empty, newly created served repository must not appear to have a
// successful review snapshot.
func markChecked(repository string) (err error) {
	path := filepath.Join(repository, checkedMarker)
	file, err := os.CreateTemp(repository, ".checked-")
	if err != nil {
		return errors.New("could not record checked Git review state")
	}
	defer func() {
		if cleanupErr := os.Remove(file.Name()); cleanupErr != nil && !os.IsNotExist(cleanupErr) {
			err = errors.Join(err, errors.New("could not clean up temporary Git review marker"))
		}
	}()
	_, writeErr := file.WriteString("checked\n")
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		return errors.New("could not record checked Git review state")
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return errors.New("could not publish checked Git review state")
	}
	return nil
}

func requireChecked(repository string) error {
	path := filepath.Join(repository, checkedMarker)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return errors.New("no checked Git review state is available")
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "checked\n" {
		return errors.New("no checked Git review state is available")
	}
	return nil
}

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
	trusted, objects []string, report, observe func(string, HistoryResult)) ([]RejectedBranch, error) {
	git := string(m.Git)
	publish := func() ([]RejectedBranch, error) {
		return publishCheckedBranches(ctx, git, incoming, served, trusted, objects, m.policy(), report, observe)
	}
	refused, err := publish()
	if err == nil || !brokenHistory(ctx, git, served) {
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
// private served repository, then changes its refs in one native transaction.
// Existing destination history must be supplied explicitly from trusted state.
// Any extra object directories are used only for inspection. Previously
// checked objects may remain in served
// after a ref is pruned, but unchecked incoming objects are never copied.
// The caller owns both repositories and holds the project review lock for
// the entire operation, including the incoming refresh and any subsequent
// read of served. Neither repository may be the sandbox working copy.
func PublishCheckedBranches(ctx context.Context, git, incoming, served string, destination, objects []string, policy pathpolicy.PathPolicy, reportReview func(string, HistoryResult)) ([]RejectedBranch, error) {
	return publishCheckedBranches(ctx, git, incoming, served, destination, objects, policy, reportReview, nil)
}

func publishCheckedBranches(ctx context.Context, git, incoming, served string, destination, objects []string,
	policy pathpolicy.PathPolicy, reportReview, observe func(string, HistoryResult)) ([]RejectedBranch, error) {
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
	reviewed := make(map[string]HistoryResult)
	historyContext := withObjectDirectories(ctx, objects)
	for _, ref := range sortedRefs(branches) {
		tip := branches[ref]
		history, err := CheckHistory(historyContext, git, incoming, tip, destination, policy, ReviewFetch)
		if err != nil {
			return nil, err
		}
		if observe != nil {
			observe(ref, history)
		}
		if refused := history.withOutcome(ReviewFetch, historyRefused); len(refused) != 0 {
			rejected = append(rejected, RejectedBranch{Ref: ref, Comparisons: refused})
			continue
		}
		approved[ref] = tip
		if review := history.withOutcome(ReviewFetch, historyReviewRequired); len(review) != 0 {
			reviewed[ref] = review
		}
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
		if err := fetch.Run(); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, errors.New("could not copy checked Git review history")
		}
	}
	var transaction strings.Builder
	transaction.WriteString("start\n")
	for _, ref := range sortedRefs(approved) {
		tip := approved[ref]
		old, exists := previous[ref]
		if !exists {
			old = strings.Repeat("0", len(tip))
		}
		if tip != old {
			transaction.WriteString("update " + ref + " " + tip + " " + old + "\n")
		}
	}
	for _, ref := range sortedRefs(previous) {
		if _, keep := approved[ref]; !keep {
			transaction.WriteString("delete " + ref + " " + previous[ref] + "\n")
		}
	}
	transaction.WriteString("prepare\ncommit\n")
	if _, err := localGit(ctx, git, served, transaction.String(), "update-ref", "--stdin"); err != nil {
		return nil, err
	}
	if err := markChecked(served); err != nil {
		return nil, err
	}
	if reportReview != nil {
		for _, ref := range sortedRefs(approved) {
			if hits := reviewed[ref]; len(hits) != 0 {
				reportReview(ref, hits)
			}
		}
	}
	return rejected, nil
}
