package configuration

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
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

// GNU realpath -m resolves symlinks even across missing ancestors, including
// dangling symlinks whose targets would be created inside the project.
func physical(name, path, mode string) (string, error) {
	if control.MatchString(path) {
		return "", fmt.Errorf("%s path contains an ASCII control character", name)
	}
	out, err := exec.Command("realpath", mode, "--", path).Output()
	resolved, ok := strings.CutSuffix(string(out), "\n")
	if err != nil || !ok || !filepath.IsAbs(resolved) || control.MatchString(resolved) {
		return "", fmt.Errorf("cannot resolve %s for isolation checks", name)
	}
	return resolved, nil
}

func boundary(project, home, state string) error {
	if home == "" {
		return errors.New("HOME is required for project isolation")
	}
	project, err := physical("project", project, "-e")
	if err != nil {
		return err
	}
	home, err = physical("host HOME", home, "-e")
	if err != nil {
		return err
	}
	state, err = physical("runtime state", state, "-m")
	if err != nil {
		return err
	}
	if project == "/" || project == home || strings.HasPrefix(home, project+"/") {
		return fmt.Errorf("project %s contains host HOME %s; select a project below or outside HOME", project, home)
	}
	if project == state || strings.HasPrefix(state, project+"/") {
		return fmt.Errorf("project %s contains jailbox runtime state %s; move the state outside the project", project, state)
	}
	return nil
}

func ResourcePrefix(project, id string) string   { return resourcePrefix(project, id) }
func Boundary(project, home, state string) error { return boundary(project, home, state) }
