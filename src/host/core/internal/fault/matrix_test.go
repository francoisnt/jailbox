//go:build jailbox_matrix

package fault

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSelectedMutation(t *testing.T) {
	for _, mode := range []string{"before", "after", "barrier"} {
		root := t.TempDir()
		path := filepath.Join(root, "events")
		t.Setenv("LIFECYCLE_EVENTS", path)
		t.Setenv("LIFECYCLE_FAULT_AT", "2")
		t.Setenv("LIFECYCLE_FAULT_MODE", mode)
		t.Setenv("LIFECYCLE_READY", filepath.Join(root, "ready"))
		t.Setenv("LIFECYCLE_RELEASE", filepath.Join(root, "release"))
		for _, name := range []string{"events", "release"} {
			if err := os.WriteFile(filepath.Join(root, name), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		op := func() error { calls++; return nil }
		if Do("one", op) != nil || Do("two", op) == nil {
			t.Fatal(mode)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "resource one\nresource two\n" || calls == 1 != (mode == "before") {
			t.Fatal(mode, string(data), calls, err)
		}
		if mode == "barrier" {
			if data, err := os.ReadFile(os.Getenv("LIFECYCLE_READY")); err != nil || string(data) != "ready\n" {
				t.Fatal("missing barrier")
			}
		}
	}
}
