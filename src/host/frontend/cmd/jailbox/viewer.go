package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

// Read viewer settings with an explicit, uninitialized Git directory so
// discovery cannot load repository or worktree settings. The viewer later
// runs in its own private repository with only the captured settings.
func snapshotViewerConfig(ctx context.Context, git, directory, project string) ([]string, error) {
	cmd := exec.CommandContext(ctx, git, "config", "--null", "--includes", "--show-origin", "--get-regexp",
		`^((diff|merge)\.(tool|guitool)$|(difftool|mergetool|include|includeif)\.)`)
	cmd.Dir = directory
	cmd.Env = append(displayEnv(true), "GIT_DIR="+filepath.Join(directory, ".git"))
	output, err := cmd.Output()
	if err != nil && (!noIndexDifferences(err) || len(output) != 0) {
		return nil, errors.New("could not read Git difftool settings outside the host checkout")
	}

	env := isolatedDisplayEnv()
	count := 0
	for len(output) != 0 {
		origin, rest, ok := bytes.Cut(output, []byte{0})
		record, remaining, complete := bytes.Cut(rest, []byte{0})
		if !ok || !complete {
			return nil, errors.New("invalid Git difftool settings")
		}
		output = remaining
		if err := validateViewerConfigOrigin(string(origin), directory, project); err != nil {
			return nil, err
		}
		key, value, hasValue := strings.Cut(string(record), "\n")
		if strings.HasPrefix(key, "include.") || strings.HasPrefix(key, "includeif.") {
			continue // Includes have already been read and checked.
		}
		if !hasValue {
			value = "true"
		}
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", count, key), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", count, value))
		count++
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", count)), nil
}

func validateViewerConfigOrigin(origin, directory, project string) error {
	if origin == "command line:" {
		return nil // Caller-supplied GIT_CONFIG_* settings.
	}
	path, ok := strings.CutPrefix(origin, "file:")
	if !ok || path == "" {
		return errors.New("could not locate the source of Git difftool settings")
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(directory, path)
	}
	// Reject includes inside the checkout as well as symlinks leading there.
	if withinProject(project, path) {
		return errors.New("Git difftool settings must come from outside the host checkout")
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || withinProject(project, resolved) {
		return errors.New("Git difftool settings must come from outside the host checkout")
	}
	return nil
}

func (d reviewDisplay) prepareViewer(ctx context.Context) (string, error) {
	if d.viewerError != nil {
		return "", d.viewerError
	}
	root, err := os.MkdirTemp(d.directory, "viewer-")
	if err != nil {
		return "", err
	}
	// The repository's working tree stays empty. Stage input blobs in a
	// sibling directory with fixed names so Git never reads a candidate path.
	project := filepath.Join(root, "comparison")
	if err := d.viewerGit(ctx, root, "", "init", "--quiet", "--template=", "--object-format=sha1", project).Run(); err != nil {
		os.RemoveAll(root)
		return "", errors.New("could not initialize the private diff viewer repository")
	}
	return root, nil
}

func (d reviewDisplay) viewerGit(ctx context.Context, root, index string, args ...string) *exec.Cmd {
	project := filepath.Join(root, "comparison")
	cmd := exec.CommandContext(ctx, d.git, args...)
	cmd.Dir = root
	cmd.Env = append(isolatedDisplayEnv(), "GIT_DIR="+filepath.Join(project, ".git"), "GIT_WORK_TREE="+project)
	if index != "" {
		cmd.Env = append(cmd.Env, "GIT_INDEX_FILE="+filepath.Join(root, index))
	}
	return cmd
}

func (d reviewDisplay) viewCommit(ctx context.Context, root string, changes []reviewprotocol.Change, input io.Reader) error {
	for _, change := range changes {
		if !validViewerPath(string(change.Path)) {
			return fmt.Errorf("the viewer cannot use path %q in its temporary tree", change.Path)
		}
	}
	objects, err := d.writeViewerBlobs(ctx, root, changes)
	if err != nil {
		return err
	}
	before, err := d.viewerTree(ctx, root, "before-index", changes, objects, true)
	if err != nil {
		return err
	}
	after, err := d.viewerTree(ctx, root, "after-index", changes, objects, false)
	if err != nil {
		return err
	}
	if before == after {
		return nil
	}
	cmd := exec.CommandContext(ctx, d.git, "--no-pager", "difftool", "--dir-diff", "--no-symlinks",
		"--no-prompt", "--trust-exit-code", "--no-renames", "--no-ext-diff", "--no-textconv", before, after, "--")
	cmd.Dir = filepath.Join(root, "comparison")
	cmd.Env = append(append([]string(nil), d.viewerEnv...), "TMPDIR="+root)
	if err := d.output.Flush(); err != nil {
		return err
	}
	// Pass through the actual terminal so terminal-based tools can use it.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, d.viewerOut, d.diagnostics
	if err := cmd.Run(); err != nil {
		return errors.New("the host Git difftool did not complete; terminal review is still available")
	}
	return ctx.Err()
}

func validViewerPath(path string) bool {
	if !filepath.IsLocal(path) || path == "." || filepath.Clean(path) != path || strings.ContainsRune(path, 0) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// Only opaque numbered files are read by hash-object. Symlinks and gitlinks
// become ordinary files containing their checked payload or commit ID.
func (d reviewDisplay) writeViewerBlobs(ctx context.Context, root string, changes []reviewprotocol.Change) (map[reviewprotocol.Object]string, error) {
	objects := make(map[reviewprotocol.Object]string)
	var order []reviewprotocol.Object
	var paths strings.Builder
	for _, change := range changes {
		for _, object := range []reviewprotocol.Object{change.Before, change.After} {
			if _, seen := objects[object]; seen || object.Mode == "000000" {
				continue
			}
			data, err := d.displayContents(object)
			if err != nil {
				return nil, err
			}
			name := fmt.Sprintf("blob-%d", len(order))
			if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
				return nil, err
			}
			paths.WriteString(name + "\n")
			objects[object] = ""
			order = append(order, object)
		}
	}
	defer func() {
		for name := range strings.Lines(paths.String()) {
			os.Remove(filepath.Join(root, strings.TrimSuffix(name, "\n")))
		}
	}()
	cmd := d.viewerGit(ctx, root, "", "hash-object", "--no-filters", "-w", "--stdin-paths")
	cmd.Stdin = strings.NewReader(paths.String())
	output, err := cmd.Output()
	ids := strings.Fields(string(output))
	if err != nil || len(ids) != len(order) {
		return nil, errors.New("could not store the checked diff viewer contents")
	}
	for i, object := range order {
		objects[object] = ids[i]
	}
	return objects, nil
}

func (d reviewDisplay) viewerTree(ctx context.Context, root, index string, changes []reviewprotocol.Change, objects map[reviewprotocol.Object]string, before bool) (string, error) {
	defer os.Remove(filepath.Join(root, index))
	var records strings.Builder
	for _, change := range changes {
		object := change.After
		if before {
			object = change.Before
		}
		if object.Mode == "000000" {
			continue
		}
		mode := "100644"
		if object.Mode == "100755" {
			mode = object.Mode
		}
		fmt.Fprintf(&records, "%s %s\t%s\x00", mode, objects[object], change.Path)
	}
	cmd := d.viewerGit(ctx, root, index, "-c", "core.protectHFS=true", "-c", "core.protectNTFS=true",
		"update-index", "-z", "--index-info")
	cmd.Stdin = strings.NewReader(records.String())
	if err := cmd.Run(); err != nil {
		return "", errors.New("could not stage the checked diff viewer paths")
	}
	tree, err := d.viewerGit(ctx, root, index, "write-tree").Output()
	if err != nil {
		return "", errors.New("could not write the checked diff viewer tree")
	}
	return strings.TrimSpace(string(tree)), nil
}
