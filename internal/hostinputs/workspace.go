package hostinputs

import (
	"errors"
	"os"
	"path/filepath"
)

// CheckoutMarkerRoot locates the nearest checkout marker without invoking Git.
func CheckoutMarkerRoot(project string) (string, error) {
	for root := project; ; root = filepath.Dir(root) {
		_, err := os.Lstat(filepath.Join(root, ".git"))
		if err == nil {
			return root, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if root == filepath.Dir(root) {
			return "", nil
		}
	}
}

// Workspace identifies the access granted to the sandbox without running Git.
func Workspace(project, mode string) (string, error) {
	marker, err := CheckoutMarkerRoot(project)
	if err != nil {
		return "", errors.New("could not inspect project Git checkout")
	}
	if marker == "" {
		return "directory", nil
	}
	if mode == "off" {
		return "checkout", nil
	}
	return "clone", nil
}
