package configuration

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/francoisnt/jailbox/internal/hostinputs"
)

// Keep the historical 24-byte limit before combining consecutive dashes.
// Podman image names require lowercase ASCII, including on Unicode hosts.
func resourcePrefix(project, id string) string {
	base := []byte(filepath.Base(project))
	var slug strings.Builder
	dash := false
	for _, b := range base[:min(len(base), 24)] {
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b >= 'a' && b <= 'z' || b >= '0' && b <= '9' {
			if dash {
				slug.WriteByte('-')
				dash = false
			}
			slug.WriteByte(b)
		} else {
			dash = slug.Len() != 0
		}
	}
	if slug.Len() == 0 {
		return "jailbox-" + id
	}
	return "jailbox-" + slug.String() + "-" + id
}

func physical(name, path string, allowMissing bool) (string, error) {
	if control.MatchString(path) {
		return "", fmt.Errorf("%s path contains an ASCII control character", name)
	}
	failure := fmt.Errorf("cannot resolve %s for isolation checks", name)
	if path == "" {
		return "", failure
	}
	if !filepath.IsAbs(path) {
		cwd, err := os.Getwd()
		if err != nil {
			return "", failure
		}
		path = cwd + "/" + path
	}

	// Expand links before processing .., even when a target is missing.
	// Cleaning the whole path first could hide a link into the project.
	resolved := "/"
	links := 0
	for path != "" {
		part, rest, more := strings.Cut(path, "/")
		path = rest
		switch part {
		case "", ".":
			continue
		case "..":
			resolved = filepath.Dir(resolved)
			continue
		}
		next := filepath.Join(resolved, part)
		info, err := os.Lstat(next)
		if allowMissing && errors.Is(err, os.ErrNotExist) {
			resolved = next
			continue
		}
		if err != nil {
			return "", failure
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			target, err := os.Readlink(next)
			if err != nil || links > 255 {
				return "", failure
			}
			if filepath.IsAbs(target) {
				resolved = "/"
			}
			if more {
				target += "/" + path
			}
			path = target
			continue
		}
		// Looking up . requires search permission, even before .. or at
		// the end of the path. Listing the directory would require read too.
		if info.IsDir() || more {
			if _, err := os.Stat(next + "/."); err != nil {
				return "", failure
			}
		}
		resolved = next
	}
	if control.MatchString(resolved) {
		return "", failure
	}
	return resolved, nil
}

func boundary(project, home, state string) error {
	if home == "" {
		return errors.New("HOME is required for project isolation")
	}
	project, err := physical("project", project, false)
	if err != nil {
		return err
	}
	home, err = physical("host HOME", home, false)
	if err != nil {
		return err
	}
	state, err = physical("runtime state", state, true)
	if err != nil {
		return err
	}
	if inside, err := hostinputs.ContainsPath(project, home, false); err != nil {
		return fmt.Errorf("cannot resolve host HOME for isolation checks: %w", err)
	} else if inside {
		return fmt.Errorf("project %s contains host HOME %s; select a project below or outside HOME", project, home)
	}
	if inside, err := hostinputs.ContainsPath(project, state, true); err != nil {
		return fmt.Errorf("cannot resolve runtime state for isolation checks: %w", err)
	} else if inside {
		return fmt.Errorf("project %s contains jailbox runtime state %s; move the state outside the project", project, state)
	}
	if _, err := os.Stat(state); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		if inside, err := hostinputs.ContainsPath(state, project, false); err != nil {
			return fmt.Errorf("cannot resolve project for isolation checks: %w", err)
		} else if inside {
			return fmt.Errorf("project %s is inside jailbox runtime state %s. Move the project outside it before launching", project, state)
		}
	}
	return nil
}

func ResourcePrefix(project, id string) string   { return resourcePrefix(project, id) }
func Boundary(project, home, state string) error { return boundary(project, home, state) }
