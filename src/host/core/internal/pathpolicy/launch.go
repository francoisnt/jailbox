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

func PublishFile(input io.Reader, diagnostics io.Writer, directory, mode, digest, commit, project, source string) error {
	policy, err := pathpolicy.ReadPolicy(input)
	if err != nil {
		return err
	}
	var out strings.Builder
	if err := pathpolicy.WriteRulesFile(&out, policy.PathPolicy, mode, digest, commit); err != nil {
		return err
	}
	if mode != "off" {
		warnMissingPaths(diagnostics, project, source, policy.ExplicitPaths)
	}
	// The SSH generation owns cleanup. It is mounted only after a complete
	// file has been written successfully.
	if err := os.Mkdir(directory, 0755); err != nil {
		return err
	}
	name := filepath.Join(directory, pathpolicy.RulesFileName)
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
