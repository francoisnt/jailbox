//go:build linux || darwin

package hostinputs

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func OpenFile(project, path string) (*os.File, error) {
	if !filepath.IsLocal(path) || filepath.Clean(path) != path {
		return nil, errors.New("invalid permission input path")
	}
	name := filepath.Join(project, path)
	resolved, err := filepath.EvalSymlinks(name)
	if err != nil || resolved != name {
		return nil, errors.New("permission input is missing or contains a symlink")
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}

	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("permission input must be a regular file")
	}
	return f, nil
}

func FileDigest(project, path string) (string, error) {
	f, err := OpenFile(project, path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// SetupScripts pairs the host input provider with its sandbox recipient.
type SetupScripts struct {
	Provider, Recipient string
}

// SetupPair binds the original project-relative names to the bytes of
// either the selected sources or the two private copies core will use.
func SetupPair(project string, selected, staged SetupScripts) (string, error) {
	if selected.Provider == "" {
		return "", nil
	}
	hash := func(path, staged string) (string, error) {
		if staged != "" {
			return FileDigest(filepath.Dir(staged), filepath.Base(staged))
		}
		return FileDigest(project, path)
	}
	a, err := hash(selected.Provider, staged.Provider)
	if err != nil {
		return "", fmt.Errorf("SETUP_INPUT_SCRIPT: %w", err)
	}
	b, err := hash(selected.Recipient, staged.Recipient)
	if err != nil {
		return "", fmt.Errorf("HOME_SETUP_SCRIPT: %w", err)
	}
	return Digest(selected.Provider, a, selected.Recipient, b), nil
}

// HasEntries checks for saved work without opening any entry or listing
// the whole folder. Callers verify the portal and its unmounted parent.
func HasEntries(path string) (bool, error) {
	dir, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false, err
	}
	defer dir.Close()
	_, err = dir.Readdirnames(1)
	if err == io.EOF {
		return false, nil
	}
	return err == nil, err
}
