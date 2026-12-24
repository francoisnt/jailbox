// Package pathpolicy prepares the immutable host mount for launch policy.
package pathpolicy

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
)

type Launch struct{ Directory, Mode, Digest, Commit, Project, Source string }

func PublishFile(policy pathpolicy.Resolved, diagnostics io.Writer, l Launch) error {
	var out strings.Builder
	if err := policy.WriteRulesFile(&out, l.Mode, l.Digest, l.Commit); err != nil {
		return err
	}
	if l.Mode != "off" {
		warnMissingPaths(diagnostics, l.Project, l.Source, policy.ExplicitPaths)
	}
	// The SSH generation owns cleanup. It is mounted only after a complete
	// file has been written successfully.
	if err := os.Mkdir(l.Directory, 0755); err != nil {
		return err
	}
	name := filepath.Join(l.Directory, pathpolicy.RulesFileName)
	if err := os.WriteFile(name, []byte(out.String()), 0444); err != nil {
		return err
	}
	return os.Chmod(name, 0444)
}

func warnMissingPaths(diagnostics io.Writer, project, clone string, paths []string) {
	hostRoot, err := os.OpenRoot(project)
	if err != nil {
		return
	}
	defer hostRoot.Close()
	cloneRoot, err := os.OpenRoot(clone)
	if err != nil {
		return
	}
	defer cloneRoot.Close()
	for _, path := range paths {
		_, hostErr := hostRoot.Lstat(path)
		_, cloneErr := cloneRoot.Lstat(path)
		if os.IsNotExist(hostErr) && os.IsNotExist(cloneErr) {
			fmt.Fprintf(diagnostics, "Warning: declared path %q is absent from both checkouts.\n", path)
		}
	}
}
