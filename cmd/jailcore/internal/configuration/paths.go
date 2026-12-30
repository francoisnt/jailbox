package configuration

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/francoisnt/jailbox/internal/configapi"
	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"golang.org/x/sys/unix"
)

// Paths are lexically validated by Load. Inspect every component inside
// the physical root, including ancestors of absent relay declarations.
func checkPath(root *os.Root, key, path string, allowMissing bool) (os.FileInfo, error) {
	var info os.FileInfo
	var err error
	current := ""
	for part := range strings.SplitSeq(path, "/") {
		current = filepath.Join(current, part)
		info, err = root.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if allowMissing {
				return nil, nil
			}
			return nil, fmt.Errorf("%s path does not exist: %s", key, path)
		}
		if err != nil {
			return nil, fmt.Errorf("cannot inspect %s path %q: %w", key, path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || current != path && !info.IsDir() {
			return nil, fmt.Errorf("%s path contains a symlink or non-directory component: %s", key, path)
		}
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s path is not a regular file or directory: %s", key, path)
	}
	return info, nil
}

var interpreter = regexp.MustCompile(`^#![[:blank:]]*[^[:space:]]`)

func shebang(file *os.File, key string) error {
	first, err := io.ReadAll(io.LimitReader(file, 255))
	if err != nil {
		return err
	}
	if !interpreter.Match(first) {
		return fmt.Errorf("%s must begin with an interpreter line (#!)", key)
	}
	return nil
}

func (c Config) setup(root *os.Root, key, mode string) error {
	path := c.Scalars[key]
	for _, hidden := range c.Arrays["HIDDEN_PATHS"] {
		if overlap(path, hidden) {
			return fmt.Errorf("%s path '%s' conflicts with HIDDEN_PATHS path '%s'", key, path, hidden)
		}
	}
	// A running container can still have a valid bind after a host rename.
	if mode == "mounted" {
		return nil
	}
	info, err := checkPath(root, key, path, false)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || mode == "initialize" && unix.Access(filepath.Join(root.Name(), path), unix.R_OK|unix.X_OK) != nil {
		return fmt.Errorf("%s must be a readable executable regular file: %s", key, path)
	}
	if mode == "bind" {
		return nil
	}
	f, err := root.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return shebang(f, key)
}

func (c Config) checkReadonly(project string, relay bool) error {
	root, err := os.OpenRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, path := range c.Arrays["READONLY_PATHS"] {
		if _, err := checkPath(root, "READONLY_PATHS", path, relay); err != nil {
			return err
		}
	}
	return nil
}

// Each resolution binds mount and publication decisions to the same declarations.
type Policy = pathpolicy.Resolved

func (c Config) Resolve(project, mode, containerfile string, relay bool) (Policy, error) {
	if mode != "mounted" && mode != "initialize" && mode != "bind" {
		return Policy{}, errors.New("invalid setup validation mode")
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return Policy{}, err
	}
	defer root.Close()
	var declarations pathpolicy.Declarations
	declarations.RootWritable = len(c.Arrays["WRITABLE_PATHS"]) == 0
	for _, key := range configapi.ArrayKeys {
		kind := arrayKinds[key]
		if kind == "set" {
			continue
		}
		for _, path := range c.Arrays[key] {
			if _, err := checkPath(root, key, path, relay); err != nil {
				return Policy{}, err
			}
			if err := declarations.Add(kind, path); err != nil {
				return Policy{}, err
			}
		}
	}
	for _, key := range scripts {
		if path := c.Scalars[key]; path != "" {
			if err := c.setup(root, key, mode); err != nil {
				return Policy{}, err
			}
			if err := declarations.Add("automatic-anchor", path); err != nil {
				return Policy{}, err
			}
		}
	}
	if containerfile != "" {
		canonical, err := trusted(containerfile, "launch input", false)
		if err != nil {
			return Policy{}, err
		}
		rel, err := filepath.Rel(project, canonical)
		if err != nil {
			return Policy{}, err
		}
		if filepath.IsLocal(rel) {
			if !pathpolicy.ValidPath(rel) {
				return Policy{}, fmt.Errorf("invalid launch input path %q", rel)
			}
			if err := declarations.Add("automatic-anchor", rel); err != nil {
				return Policy{}, err
			}
		}
	}
	return declarations.Resolve(relay)
}

func (c Config) CheckReadonly(project string, relay bool) error {
	return c.checkReadonly(project, relay)
}

func (c Config) Stage(project, key string, dest *os.File) error {
	root, err := os.OpenRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = c.setup(root, key, "initialize"); err != nil {
		return err
	}
	src, err := root.OpenFile(c.Scalars[key], os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err = io.Copy(dest, src); err != nil {
		return err
	}
	if _, err = dest.Seek(0, 0); err != nil {
		return err
	}
	return shebang(dest, key)
}
