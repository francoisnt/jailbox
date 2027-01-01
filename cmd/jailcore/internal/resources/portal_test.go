package resources

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPortalParentCannotRedirectOperations(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	parent := root + "/portals"
	target := root + "/other"
	if err := os.MkdirAll(target+"/project", 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, parent); err != nil {
		t.Fatal(err)
	}
	path := parent + "/project"
	if _, err := CreatePortal(parent + "/new"); err == nil {
		t.Fatal("created through link")
	}
	if _, err := PortalExists(path); err == nil {
		t.Fatal("looked up through link")
	}
	if _, err := PortalToken(path); err == nil {
		t.Fatal("accepted mount through link")
	}
	if err := RemoveEmptyPortal(path); err == nil {
		t.Fatal("rolled back through link")
	}
	if err := RemovePortal(path); err == nil {
		t.Fatal("cleaned through link")
	}
	if _, err := os.Stat(target + "/project"); err != nil {
		t.Fatal(err)
	}
}
