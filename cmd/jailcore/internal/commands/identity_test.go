package commands

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/projectidentity"
)

func TestPartialStateRemovalKeepsIdentity(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can remove a file in a read-only directory")
	}
	l := fixtureLaunch(t, nil)
	blocked := filepath.Join(l.paths.dir, "unrelated")
	if err := os.MkdirAll(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocked, "leftover"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blocked, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(blocked, 0700) })
	path := filepath.Join(l.paths.dir, projectidentity.File)
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := l.removeState(); err == nil {
		t.Fatal("cleanup unexpectedly succeeded")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatal("cleanup removed identity before all remaining files", err)
	}
	if err := os.Chmod(blocked, 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.removeState(); err != nil || !missing(l.paths.dir) {
		t.Fatal("cleanup retry", err)
	}
}
