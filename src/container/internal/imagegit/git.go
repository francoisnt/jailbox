// Package imagegit finds the Git selected in the wrapper image, independently
// of executable overrides in the sandbox home or worktree.
package imagegit

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func Path() (string, error) {
	data, err := os.ReadFile("/usr/local/lib/jailbox/image-git-path")
	if err != nil {
		return "", err
	}
	path := strings.TrimSuffix(string(data), "\n")
	if !filepath.IsAbs(path) || strings.ContainsAny(path, "\x00\r\n") {
		return "", errors.New("invalid image Git path")
	}
	return path, nil
}

// Command keeps the image's ordinary configuration and excludes any
// invocation-specific repository, index or config environment.
func Command(git string, args ...string) *exec.Cmd {
	cmd := exec.Command(git, args...)
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "GIT_") {
			cmd.Env = append(cmd.Env, entry)
		}
	}
	return cmd
}
