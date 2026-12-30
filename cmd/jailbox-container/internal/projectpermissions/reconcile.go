// Package projectpermissions applies advisory owner-write bits inside the
// sandbox clone. The relay's publication check is independent of these bits.
package projectpermissions

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailbox-container/internal/imagegit"
	"github.com/francoisnt/jailbox/internal/forwardproto"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

func Run(diagnostics io.Writer, launch bool) error {
	file, err := os.Open(pathpolicy.RulesFile)
	if err != nil {
		return err
	}
	defer file.Close()
	policy, apply, err := permissionPolicy(file, launch)
	if err != nil || !apply {
		return err
	}
	git, err := imagegit.Path()
	if err != nil {
		return err
	}
	return reconcile(git, forwardproto.Project, policy, diagnostics)
}

func permissionPolicy(file io.Reader, launch bool) (pathpolicy.PathPolicy, bool, error) {
	policy, relay, err := pathpolicy.ReadRulesFile(file)
	if err != nil {
		return pathpolicy.PathPolicy{}, false, err
	}
	// Launch also repairs permissions left by an earlier, stricter policy.
	return policy, relay && (launch || !policy.RootWritable || len(policy.ReadOnly) != 0), nil
}

func reconcile(git, project string, policy pathpolicy.PathPolicy, diagnostics io.Writer) error {
	if info, err := os.Lstat(filepath.Join(project, ".git")); err != nil || !info.IsDir() {
		return fmt.Errorf("sandbox clone needs a real .git directory")
	}
	// Fix the worktree and use its real index even when invoked from a Git
	// hook. Git already knows which untracked directories it can skip.
	// An empty monitor path also disables it in Git versions that predate
	// boolean fsmonitor settings.
	list := func(args ...string) ([]byte, error) {
		cmd := imagegit.Command(git, append([]string{
			"--git-dir=.git", "--work-tree=.",
			"-c", "core.fsmonitor=", "-c", "core.untrackedCache=false",
			"ls-files", "-z",
		}, args...)...)
		cmd.Dir = project
		// Sparse index expansion can read tree objects. Never fetch them as
		// a side effect of checking permissions.
		cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_OPTIONAL_LOCKS=0")
		cmd.Stderr = diagnostics
		return cmd.Output()
	}
	files, err := list("--cached", "--others", "--exclude-standard")
	if err != nil {
		return fmt.Errorf("could not list clone files: %w", err)
	}
	unmerged, err := list("--unmerged")
	if err != nil {
		fmt.Fprintf(diagnostics, "Warning: could not inspect Git conflicts; leaving clone files writable: %v\n", err)
	}
	conflictsUnknown := err != nil
	conflicts := make(map[string]bool)
	for record := range gitRecords(unmerged) {
		_, name, _ := bytes.Cut(record, []byte{'\t'})
		conflicts[string(name)] = true
	}
	tree, err := openTree(project)
	if err != nil {
		return err
	}
	defer tree.close()
	readOnly := policy.AdvisoryReadOnly()
	failures := 0
	var firstError error
	for record := range gitRecords(files) {
		name := string(record)
		if !pathpolicy.ValidPath(name) || name == ".git" || strings.HasPrefix(name, ".git/") {
			continue
		}
		writable := conflictsUnknown || conflicts[name] || !readOnly(name)
		if err := tree.setWritable(name, writable); err != nil {
			failures++
			if firstError == nil {
				firstError = fmt.Errorf("%q: %w", name, err)
			}
		}
	}
	if failures != 0 {
		return fmt.Errorf("could not update %d clone file permissions (first failure: %w)", failures, firstError)
	}
	return nil
}

func gitRecords(data []byte) func(func([]byte) bool) {
	return bytes.SplitSeq(bytes.TrimSuffix(data, []byte{0}), []byte{0})
}
