package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/internal/reviewprotocol"
)

type reviewDisplay struct {
	git         string
	directory   string
	blobs       map[string][]byte
	omitted     map[string]int64
	viewerEnv   []string
	viewerError error
	output      *bufio.Writer
	viewerOut   io.Writer
	diagnostics io.Writer
}

func newReviewDisplay(ctx context.Context, project string, p reviewprotocol.Prepared, output *bufio.Writer, viewerOut, diagnostics io.Writer) (reviewDisplay, error) {
	git, err := exec.LookPath("git")
	if err != nil {
		return reviewDisplay{}, errors.New("host Git is required to display a review")
	}
	git, err = filepath.Abs(git)
	if err != nil {
		return reviewDisplay{}, err
	}
	if withinProject(project, git) {
		return reviewDisplay{}, errors.New("the Git executable for review must be outside the host checkout")
	}
	resolvedGit, err := filepath.EvalSymlinks(git)
	if err != nil {
		return reviewDisplay{}, err
	}
	if withinProject(project, resolvedGit) {
		return reviewDisplay{}, errors.New("the Git executable for review must be outside the host checkout")
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return reviewDisplay{}, err
	}
	temp, err = filepath.Abs(temp)
	if err != nil {
		return reviewDisplay{}, err
	}
	if withinProject(project, temp) {
		temp, err = filepath.EvalSymlinks("/tmp")
		if err != nil || withinProject(project, temp) {
			return reviewDisplay{}, errors.New("review needs a temporary directory outside the host checkout")
		}
	}
	dir, err := os.MkdirTemp(temp, "jailbox-review-")
	if err != nil {
		return reviewDisplay{}, errors.New("could not create private review display files")
	}
	env, viewerErr := snapshotViewerConfig(ctx, resolvedGit, dir, project)
	return reviewDisplay{
		git: resolvedGit, directory: dir, blobs: p.Blobs, omitted: p.OmittedBlobs,
		viewerEnv: env, viewerError: viewerErr, output: output, viewerOut: viewerOut, diagnostics: diagnostics,
	}, nil
}

func withinProject(project, path string) bool {
	relative, err := filepath.Rel(project, path)
	if err == nil && filepath.IsLocal(relative) {
		return true
	}
	root, err := os.Stat(project)
	if err != nil {
		return false
	}
	// Also cover filesystem aliases, including a different spelling on a
	// case-insensitive volume or a temporary directory reached via a link.
	for {
		if candidate, err := os.Stat(path); err == nil && os.SameFile(root, candidate) {
			return true
		}
		parent := filepath.Dir(path)
		if parent == path {
			return false
		}
		path = parent
	}
}

func (d reviewDisplay) show(ctx context.Context, commits []reviewprotocol.Commit, required, viewer bool, input io.Reader) error {
	if viewer && required {
		d.listOmissions(commits)
	}
	found := false
	var viewerDir string
	for _, commit := range commits {
		heading := false
		var viewable []reviewprotocol.Change
		for _, change := range commit.Changes {
			if required && !change.Review {
				continue
			}
			found = true
			if !heading {
				fmt.Fprint(d.output, "\nCommit ", commit.ID)
				if commit.Parent != "" {
					fmt.Fprint(d.output, " relative to ", commit.Parent)
				}
				fmt.Fprintln(d.output)
				heading = true
			}
			fmt.Fprintf(d.output, "  %s %s (%s → %s)\n", change.Status, strconv.Quote(string(change.Path)), change.Before.Mode, change.After.Mode)
			if sizes := d.omittedSizes(change); sizes != "" {
				fmt.Fprintf(d.output, "    Contents were not shown (%s).\n", sizes)
				continue
			}
			if viewer {
				viewable = append(viewable, change)
			} else if err := d.showChange(ctx, change); err != nil {
				return err
			}
		}
		if len(viewable) != 0 {
			if viewerDir == "" {
				var err error
				viewerDir, err = d.prepareViewer(ctx)
				if err != nil {
					return err
				}
				defer os.RemoveAll(viewerDir)
			}
			if err := d.viewCommit(ctx, viewerDir, viewable, input); err != nil {
				return err
			}
		}
	}
	if !found {
		fmt.Fprintln(d.output, "  None.")
	}
	return nil
}

func displayEnv(viewer bool) []string {
	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if !strings.HasPrefix(name, "GIT_") {
			env = append(env, entry)
			continue
		}
		if viewer {
			switch name {
			case "GIT_CONFIG_GLOBAL", "GIT_CONFIG_SYSTEM", "GIT_CONFIG_NOSYSTEM",
				"GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS":
				env = append(env, entry)
			default:
				if strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
					env = append(env, entry)
				}
			}
		}
	}
	return append(env, "GIT_ALLOW_PROTOCOL=", "GIT_NO_LAZY_FETCH=1")
}

func isolatedDisplayEnv() []string {
	return append(displayEnv(false), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_ATTR_NOSYSTEM=1")
}

func (d reviewDisplay) omittedSizes(change reviewprotocol.Change) string {
	var sizes []string
	if before, omitted := d.omitted[change.Before.ID]; omitted {
		sizes = append(sizes, fmt.Sprintf("%d bytes before", before))
	}
	if after, omitted := d.omitted[change.After.ID]; omitted {
		sizes = append(sizes, fmt.Sprintf("%d bytes after", after))
	}
	return strings.Join(sizes, ", ")
}

func (d reviewDisplay) listOmissions(commits []reviewprotocol.Commit) {
	if len(d.omitted) == 0 {
		return
	}
	fmt.Fprintln(d.output, "\nThese file contents were not shown.")
	for _, commit := range commits {
		for _, change := range commit.Changes {
			if sizes := d.omittedSizes(change); sizes != "" {
				fmt.Fprintf(d.output, "  %s in %s (%s)\n", strconv.Quote(string(change.Path)), commit.ID, sizes)
			}
		}
	}
	fmt.Fprintln(d.output, "To inspect them with Git, fetch the host review remote with `git fetch jailbox`. For a linked worktree, use its `jailbox-<worktree>` remote name.")
}

func (d reviewDisplay) showChange(ctx context.Context, change reviewprotocol.Change) error {
	left, err := d.materialize("before", change.Before)
	if err != nil {
		return err
	}
	right, err := d.materialize("after", change.After)
	if err != nil {
		return err
	}
	// Use relative display labels for the private files in the patch.
	if left != os.DevNull {
		left = filepath.Base(left)
	}
	if right != os.DevNull {
		right = filepath.Base(right)
	}
	cmd := exec.CommandContext(ctx, d.git, "--no-pager", "-c", "core.attributesFile="+os.DevNull,
		"diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--", left, right)
	cmd.Dir = d.directory
	cmd.Env = append(isolatedDisplayEnv(), "GIT_DIR="+filepath.Join(d.directory, ".git"))
	data, err := cmd.Output()
	if err != nil && !noIndexDifferences(err) {
		return errors.New("could not display the checked Git diff")
	}
	_, err = io.WriteString(d.output, reviewprotocol.TerminalText(data))
	return err
}

func noIndexDifferences(err error) bool {
	var status *exec.ExitError
	return errors.As(err, &status) && status.ExitCode() == 1
}

func (d reviewDisplay) materialize(name string, object reviewprotocol.Object) (string, error) {
	if object.Mode == "000000" {
		return os.DevNull, nil
	}
	content, err := d.displayContents(object)
	if err != nil {
		return "", err
	}
	path := filepath.Join(d.directory, name)
	return path, os.WriteFile(path, content, 0600)
}

func (d reviewDisplay) displayContents(object reviewprotocol.Object) ([]byte, error) {
	if object.Mode == "160000" {
		return []byte("Subproject commit " + object.ID + "\n"), nil
	}
	content, ok := d.blobs[object.ID]
	if !ok {
		return nil, errors.New("the prepared review is missing file contents")
	}
	return content, nil
}
