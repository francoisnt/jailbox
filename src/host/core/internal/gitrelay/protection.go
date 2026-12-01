// Package gitrelay contains host-side Git relay checks.
package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// PathPolicy describes the finalized project mounts. RootWritable records the
// actual root mount mode, even when every configured writable lane was removed
// from the effective list. The paths use Git's project-relative spelling.
type PathPolicy struct {
	RootWritable bool
	ReadOnly     []string
	Writable     []string
	Hidden       []string
}

func atOrBelow(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

// allows mirrors the nested mount rules: the most specific mount wins, except
// that hidden paths never become writable. A changed file that is an ancestor
// of a protected mount would replace the directory containing that mount.
func (policy PathPolicy) allows(path string) bool {
	for _, hidden := range policy.Hidden {
		if atOrBelow(path, hidden) || atOrBelow(hidden, path) {
			return false
		}
	}
	writable, specificity := policy.RootWritable, 0
	for _, lane := range policy.Writable {
		if atOrBelow(path, lane) && len(lane) > specificity {
			writable, specificity = true, len(lane)
		}
	}
	for _, protected := range policy.ReadOnly {
		if atOrBelow(protected, path) {
			return false
		}
		if atOrBelow(path, protected) && len(protected) >= specificity {
			writable, specificity = false, len(protected)
		}
	}
	return writable
}

// Violation identifies a commit and a changed path that cannot be published.
// Paths can contain arbitrary Git filename bytes; callers must quote them when
// displaying them in human-readable diagnostics.
type Violation struct {
	Commit string
	Path   string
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

func validGitPath(path string) bool {
	for _, component := range strings.Split(path, "/") {
		if component == "" || component == "." || component == ".." {
			return false
		}
	}
	return true
}

// localGit inspects only the caller's trusted, independent bare repository.
// Inherited Git context, replace objects and transports must not affect the
// history being checked, and no Git diagnostics are sent to a client.
func localGit(ctx context.Context, git, repository, input string, args ...string) ([]byte, error) {
	cmd := gitCommand(ctx, git, repository, "", append([]string{"--no-replace-objects", "--git-dir=" + repository}, args...)...)
	cmd.Stdin = strings.NewReader(input)
	output, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("could not inspect Git history (%s)", args[0])
	}
	return output, nil
}

// CheckHistory inspects every commit newly reachable from proposed, compared
// with every parent (and the empty tree for a root commit). Destination contains
// only the commit tips already reachable at this particular destination. It is
// deliberately explicit: refs in other repositories, or unchecked refs in the
// same object store, must not exempt history from inspection.
//
// Both git and repository are absolute, host-selected paths. The repository
// must be a complete, private, jailbox-owned bare repository, never the sandbox
// clone. Object IDs must resolve to commits; ref deletion and non-commit tags
// are outside this check. An error means the check did not complete and must
// not be treated as approval.
func CheckHistory(ctx context.Context, git, repository, proposed string, destination []string, policy PathPolicy) ([]Violation, error) {
	if !filepath.IsAbs(git) || !filepath.IsAbs(repository) || !validObjectID(proposed) {
		return nil, errors.New("invalid Git history inspection input")
	}
	if err := requireBareRepository(ctx, git, repository); err != nil {
		return nil, err
	}
	var revisions strings.Builder
	revisions.WriteString(proposed + "^{commit}\n")
	for _, id := range destination {
		if !validObjectID(id) || len(id) != len(proposed) {
			return nil, errors.New("invalid destination commit ID")
		}
		revisions.WriteString("^" + id + "^{commit}\n")
	}
	shallow, err := localGit(ctx, git, repository, "", "rev-parse", "--is-shallow-repository")
	if err != nil {
		return nil, err
	}
	if string(shallow) != "false\n" {
		return nil, errors.New("cannot check incomplete Git history")
	}
	commits, err := localGit(ctx, git, repository, revisions.String(), "rev-list", "--stdin")
	if err != nil {
		return nil, err
	}
	var violations []Violation
	for _, commit := range strings.Fields(string(commits)) {
		if !validObjectID(commit) || len(commit) != len(proposed) {
			return nil, errors.New("invalid Git commit enumeration")
		}
		paths, err := localGit(ctx, git, repository, "", "diff-tree", "--root", "-m", "-r",
			"--no-commit-id", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv",
			"--ignore-submodules=none", commit, "--")
		if err != nil {
			return nil, err
		}
		if len(paths) == 0 {
			continue
		}
		if paths[len(paths)-1] != 0 {
			return nil, errors.New("invalid Git path enumeration")
		}
		// A merge can report the same path relative to several parents.
		// Keep each violation once and return deterministic path order.
		blocked := make(map[string]bool)
		for pathBytes := range bytes.SplitSeq(paths[:len(paths)-1], []byte{0}) {
			path := string(pathBytes)
			if !validGitPath(path) {
				return nil, errors.New("invalid Git changed path")
			}
			if !policy.allows(path) {
				blocked[path] = true
			}
		}
		var names []string
		for path := range blocked {
			names = append(names, path)
		}
		sort.Strings(names)
		for _, path := range names {
			violations = append(violations, Violation{Commit: commit, Path: path})
		}
	}
	return violations, nil
}
