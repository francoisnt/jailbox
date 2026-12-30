package configuration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Inspect the original spelling before cleaning it. A symlink followed
// by ".." must still fail even if cleaning would remove both components.
func trusted(path, description string, directory bool) (string, error) {
	if !filepath.IsAbs(path) || control.MatchString(path) {
		return "", fmt.Errorf("invalid %s path or ASCII control character", description)
	}
	current := "/"
	for component := range strings.SplitSeq(path, "/") {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if err != nil {
			return "", fmt.Errorf("cannot inspect %s path: %w", description, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s path contains a symlink: %s", description, path)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cannot inspect %s path: %w", description, err)
	}
	if directory {
		if !info.IsDir() {
			return "", fmt.Errorf("%s path is not a directory: %s", description, path)
		}
		if unix.Access(path, unix.R_OK|unix.X_OK) != nil {
			return "", fmt.Errorf("%s path is not accessible: %s", description, path)
		}
	} else {
		if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s path is not a regular file: %s", description, path)
		}
		if unix.Access(path, unix.R_OK) != nil {
			return "", fmt.Errorf("%s path is not readable: %s", description, path)
		}
	}
	return current, nil
}

func absolute(project, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return project + "/" + path
}

type selection struct{ input, path, context string }

func (c Config) selectBuild(project, mode string) (selection, error) {
	if c.Scalars["DEV_IMAGE"] != "" {
		return selection{}, nil
	}
	configured := c.Scalars["DEV_CONTAINERFILE"]
	candidates := []string{"Containerfile", "Dockerfile", ".devcontainer/Containerfile", ".devcontainer/Dockerfile"}
	if configured != "" {
		candidates = []string{configured}
	}
	for _, name := range candidates {
		input := absolute(project, name)
		info, err := os.Lstat(input)
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			continue
		}
		if err != nil {
			return selection{}, fmt.Errorf("cannot inspect Containerfile: %w", err)
		}
		if configured == "" && !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
			continue
		}
		path, err := trusted(input, "Containerfile", false)
		if err != nil {
			return selection{}, err
		}
		s := selection{input: input, path: path}
		if mode == "build" {
			s.context, err = trusted(absolute(project, c.Scalars["DEV_BUILD_CONTEXT"]), "build context", true)
		}
		return s, err
	}
	if mode == "attach" {
		return selection{}, nil
	}
	if configured != "" {
		return selection{}, fmt.Errorf("configured Containerfile does not exist: %s", configured)
	}
	return selection{}, errors.New("no Containerfile found. Configure DEV_IMAGE or DEV_CONTAINERFILE, or add a Containerfile to the project root.")
}

type Build struct{ Input, Path, Context string }

func (c Config) Build(project, mode string) (Build, error) {
	s, err := c.selectBuild(project, mode)
	return Build{s.input, s.path, s.context}, err
}
