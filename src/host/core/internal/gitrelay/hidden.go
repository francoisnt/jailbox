package gitrelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"github.com/francoisnt/jailbox/internal/hostinputs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

// hiddenInspection uses effective ignore configuration, unlike the isolated
// relay preparation commands. These local, read-only queries do not need
// configured programs, optional index writes, or any remote transport.
// An empty monitor disables it on every supported Git: before Git 2.36,
// core.fsmonitor=false names a program called "false" to run.
func hiddenInspection(ctx context.Context, git, root string, args ...string) ([]byte, error) {
	cmd := gitCommand(ctx, git, root, "", append([]string{
		"--no-replace-objects",
		"-c", "core.fsmonitor=", "-c", "core.hooksPath=" + os.DevNull,
		"-c", "core.untrackedCache=false",
	}, args...)...)
	var env []string
	for _, entry := range cmd.Env {
		if !strings.HasPrefix(entry, "GIT_CONFIG_GLOBAL=") && !strings.HasPrefix(entry, "GIT_CONFIG_NOSYSTEM=") {
			env = append(env, entry)
		}
	}
	for _, key := range []string{"GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	cmd.Env = append(env, "GIT_OPTIONAL_LOCKS=0")
	var diagnostics bytes.Buffer
	cmd.Stderr = &diagnostics
	output, err := cmd.Output()
	// Git may succeed with only part of its ignore policy after warning
	// about an unreadable source. A diagnostic makes the result unusable,
	// including a status that would ordinarily mean absence.
	if diagnostics.Len() != 0 {
		return nil, errors.New("Git reported a diagnostic during inspection")
	}
	return output, err
}

func exitCode(err error, code int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == code
}

type hiddenCheckout struct {
	root, relative, git string
}

// openHiddenCheckout verifies that Git sees the same checkout as the nearest
// filesystem marker, including linked worktrees and enclosing repositories.
// A confirmed non-Git project needs neither a Git executable nor a Git query.
func openHiddenCheckout(ctx context.Context, git, project string) (*hiddenCheckout, error) {
	if !filepath.IsAbs(project) {
		return nil, errors.New("cannot resolve project directory")
	}
	project, err := filepath.EvalSymlinks(project)
	if err != nil {
		return nil, errors.New("cannot resolve project directory")
	}
	root, err := hostinputs.CheckoutMarkerRoot(project)
	if err != nil {
		return nil, errors.New("could not inspect Git checkout marker")
	}
	if root == "" {
		return nil, nil
	}
	if git == "" {
		git = hostGit()
	}
	if !filepath.IsAbs(git) {
		return nil, errors.New("host Git must be available outside the checkout")
	}
	git, err = filepath.EvalSymlinks(git)
	if err != nil || atOrBelow(git, root) {
		return nil, errors.New("host Git must be available outside the checkout")
	}
	top, err := hiddenInspection(ctx, git, project, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("could not determine Git checkout top level: %w", err)
	}
	actual, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil || actual != root {
		return nil, errors.New("Git checkout top level does not match its project location")
	}
	relative, err := filepath.Rel(root, project)
	if err != nil {
		return nil, errors.New("could not locate project within Git checkout")
	}
	return &hiddenCheckout{root: root, relative: filepath.ToSlash(relative), git: git}, nil
}

// hiddenCommit distinguishes a confirmed unborn branch from an unreadable
// or otherwise invalid HEAD. A selected clone commit is inspected directly.
func hiddenCommit(ctx context.Context, git, root string) (string, error) {
	const unverifiable = "could not verify current Git commit or unborn branch"
	out, err := hiddenInspection(ctx, git, root, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if err == nil {
		commit := strings.TrimSuffix(string(out), "\n")
		if validObjectID(commit) {
			return commit, nil
		}
		return "", errors.New(unverifiable)
	}
	// Only the quiet missing-revision status can mean an unborn branch.
	// Reject diagnostic errors rather than attempting a fallback.
	if !exitCode(err, 1) {
		return "", fmt.Errorf("%s: %w", unverifiable, err)
	}
	out, err = hiddenInspection(ctx, git, root, "symbolic-ref", "-q", "HEAD")
	if err != nil {
		return "", fmt.Errorf("%s: %w", unverifiable, err)
	}
	ref := strings.TrimSuffix(string(out), "\n")
	if !strings.HasPrefix(ref, "refs/heads/") {
		return "", errors.New(unverifiable)
	}
	if _, err := hiddenInspection(ctx, git, root, "check-ref-format", ref); err != nil {
		return "", fmt.Errorf("%s: %w", unverifiable, err)
	}
	out, err = hiddenInspection(ctx, git, root, "show-ref", "--verify", "--quiet", ref)
	if exitCode(err, 1) && len(out) == 0 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("%s: %w", unverifiable, err)
	}
	return "", errors.New(unverifiable)
}

type hiddenPath struct {
	name      string // the original configured spelling
	canonical string // relative to the enclosing Git root
}

// checkHiddenEntries inspects complete NUL-delimited index/tree records.
// A tracked submodule also reserves all its descendants.
func checkHiddenEntries(data []byte, source string, hidden []hiddenPath) error {
	if len(data) == 0 {
		return nil
	}
	if data[len(data)-1] != 0 {
		return fmt.Errorf("incomplete Git %s enumeration", source)
	}
	for record := range bytes.SplitSeq(data[:len(data)-1], []byte{0}) {
		header, path, ok := strings.Cut(string(record), "\t")
		fields := strings.Fields(header)
		if !ok || len(fields) != 3 || !pathpolicy.ValidPath(path) {
			return fmt.Errorf("invalid Git %s enumeration", source)
		}
		mode := fields[0]
		kind := "blob"
		switch mode {
		case "100644", "100755", "120000":
		case "160000":
			kind = "commit"
		case "040000":
			kind = "tree"
		default:
			return fmt.Errorf("invalid Git %s entry mode", source)
		}
		if source == "index" {
			if mode == "040000" {
				return errors.New("Git index enumeration contains unexpanded sparse directories")
			}
			if !validObjectID(fields[1]) || len(fields[2]) != 1 || fields[2][0] < '0' || fields[2][0] > '3' {
				return errors.New("invalid Git index entry")
			}
		} else if fields[1] != kind || !validObjectID(fields[2]) {
			return errors.New("invalid Git committed tree entry")
		}
		canonical, ok := pathpolicy.CanonicalPath(path)
		if !ok {
			return fmt.Errorf("could not verify Unicode comparison for Git %s path %q", source, path)
		}
		for _, name := range hidden {
			if atOrBelow(canonical, name.canonical) || mode == "160000" && atOrBelow(name.canonical, canonical) {
				return fmt.Errorf("tracked path %q in Git %s conflicts with hidden path %q", path, source, name.name)
			}
		}
	}
	return nil
}

// ValidateHiddenPaths checks host launch inputs only, never the retained
// clone. selectedCommit binds clone creation to the exact inspected tree.
func ValidateHiddenPaths(ctx context.Context, git, project, selectedCommit string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	fail := func(err error) error {
		return fmt.Errorf("HIDDEN_PATHS: %w; correct the host ignore/tracking policy before retrying", err)
	}
	failAll := func(err error) error {
		return fail(fmt.Errorf("%q: %w", paths, err))
	}
	checkout, err := openHiddenCheckout(ctx, git, project)
	if err != nil {
		return failAll(err)
	}
	if checkout == nil {
		if selectedCommit != "" {
			return failAll(errors.New("Git checkout marker disappeared during inspection"))
		}
		return nil
	}
	root, relative := checkout.root, checkout.relative
	git = checkout.git
	hidden := make([]hiddenPath, 0, len(paths))
	for _, path := range paths {
		if !pathpolicy.ValidMountPath(path) {
			return fail(fmt.Errorf("invalid hidden path %q", path))
		}
		name := filepath.ToSlash(filepath.Join(relative, path))
		canonical, ok := pathpolicy.CanonicalPath(name)
		if !ok {
			return fail(fmt.Errorf("could not verify Unicode comparison for hidden path %q", path))
		}
		hidden = append(hidden, hiddenPath{path, canonical})
	}
	// Check the index before ignore rules so tracked entries receive their
	// own diagnostic. ls-files without --sparse expands sparse index entries.
	index, err := hiddenInspection(ctx, git, root, "ls-files", "--stage", "--full-name", "-z")
	if err != nil {
		return failAll(fmt.Errorf("could not inspect complete Git index: %w", err))
	}
	if err := checkHiddenEntries(index, "index", hidden); err != nil {
		return fail(err)
	}
	commit := selectedCommit
	if commit == "" {
		commit, err = hiddenCommit(ctx, git, root)
		if err != nil {
			return failAll(err)
		}
	}
	if commit != "" {
		if !validObjectID(commit) {
			return failAll(errors.New("invalid selected Git commit"))
		}
		tree, err := hiddenInspection(ctx, git, root, "ls-tree", "-r", "-t", "-z", commit)
		if err != nil {
			return failAll(fmt.Errorf("could not inspect selected Git committed tree: %w", err))
		}
		if err := checkHiddenEntries(tree, "committed tree", hidden); err != nil {
			return fail(err)
		}
	}
	for _, path := range paths {
		// A ./ prefix prevents pathspec magic while check-ignore tests the
		// literal pathname using native Git ignore semantics.
		name := filepath.ToSlash(filepath.Join(relative, path))
		_, statErr := os.Lstat(filepath.Join(root, filepath.FromSlash(name)))
		if statErr != nil && !os.IsNotExist(statErr) {
			return fail(fmt.Errorf("could not inspect hidden path %q", path))
		}
		checkIgnore := func(name string) error {
			_, err := hiddenInspection(ctx, git, root, "check-ignore", "--no-index", "--quiet", "--", "./"+name)
			return err
		}
		err := checkIgnore(name)
		// An absent pathname has no type yet. Allow an ignore pattern for
		// either a file or a directory; existing paths use their real type.
		if os.IsNotExist(statErr) && exitCode(err, 1) {
			err = checkIgnore(name + "/")
		}
		if exitCode(err, 1) {
			return fail(fmt.Errorf("path %q is not ignored by Git", path))
		}
		if err != nil {
			return fail(fmt.Errorf("could not verify Git ignore rules for %q: %w", path, err))
		}
	}
	return nil
}
