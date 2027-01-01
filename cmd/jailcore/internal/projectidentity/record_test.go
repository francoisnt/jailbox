package projectidentity

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRecord(t *testing.T) {
	project, dir := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, File)
	current := func() Check {
		t.Helper()
		c, err := Inspect(dir, project)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	first := current()
	if !first.Missing || RequireGit(dir, project) == nil {
		t.Fatal("missing identity allowed Git")
	}
	if err := first.Store(t.Context(), dir, project, false); err != nil {
		t.Fatal(err)
	}
	if err := RequireGit(dir, project); err != nil {
		t.Fatal(err)
	}
	original := current()
	if err := os.Rename(project, project+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	replacement := current()
	if !replacement.Changed || RequireGit(dir, project) == nil {
		t.Fatal("accepted replacement")
	}
	if err := original.Store(t.Context(), dir, project, true); err == nil {
		t.Fatal("stale answer accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := replacement.Store(ctx, dir, project, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if current() != replacement {
		t.Fatal("interrupted write replaced record")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("temporary files: %v %v", entries, err)
	}
	if err := os.Remove(project); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(project+".old", project); err != nil {
		t.Fatal(err)
	}
	if current() != original {
		t.Fatal("original checkout no longer matches")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := current().Store(t.Context(), dir, project, true); err != nil {
		t.Fatal(err)
	}
	if !current().Pending || RequireGit(dir, project) == nil {
		t.Fatal("agreement restored Git")
	}
	if err := current().Store(t.Context(), dir, project, false); err != nil {
		t.Fatal(err)
	}
	if err := RequireGit(dir, project); err != nil {
		t.Fatal(err)
	}
}

func TestBadRecord(t *testing.T) {
	project, dir := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, File)
	for _, data := range []string{"", "ready 1:2", "invalid 1:2:3\n", "ready 1:2:1000000000\n", "ready 1:2:3\nextra"} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Inspect(dir, project); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("missing", path); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(dir, project); err == nil {
		t.Fatal("accepted symlink")
	}
}

func TestDirectoryFileNumbers(t *testing.T) {
	dir := t.TempDir()
	for _, test := range []struct {
		record  string
		now     stamp
		changed bool
	}{
		{"ready 12:0:0\n", stamp{12, 0, 0}, false},
		{"ready 12:0:0\n", stamp{13, 0, 0}, true},
		{"ready 12:123:4\n", stamp{12, 123, 5}, true},
	} {
		if err := os.WriteFile(filepath.Join(dir, File), []byte(test.record), 0600); err != nil {
			t.Fatal(err)
		}
		check, err := inspect(dir, test.now)
		if err != nil || check.Changed != test.changed || check.Missing {
			t.Fatalf("%+v: %+v %v", test, check, err)
		}
	}
}
