package sshport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func stateRoot(t *testing.T) string {
	t.Helper()
	// On macOS the system temporary directory can be spelled through /var.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func projectState(t *testing.T, root, hash string) string {
	t.Helper()
	dir := filepath.Join(root, hash)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func writeRecord(t *testing.T, dir, value string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, recordName)
	if err := os.WriteFile(path, []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func assertRecord(t *testing.T, dir, want string) {
	t.Helper()
	value, err := os.ReadFile(filepath.Join(dir, recordName))
	if err != nil || string(value) != want {
		t.Fatalf("record = %q, %v, want %q", value, err, want)
	}
}

func TestReadRecord(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		mode       os.FileMode
		want       int
	}{
		{"smallest", "1024\n", 0600, 1024},
		{"largest", "65535", 0600, 65535},
		{"leading zero", "01024\n", 0600, 0},
		{"oversized", strings.Repeat("5", 1024), 0600, 0},
		{"multiline", "1024\n\n", 0600, 0},
		{"out of range", "65536\n", 0600, 0},
		{"privileged port", "1023\n", 0600, 0},
		{"nondecimal", "abcde\n", 0600, 0},
		{"unreadable", "50222\n", 0000, 0},
		{"group write", "50222\n", 0660, 0},
		{"group read", "50222\n", 0640, 0},
		{"public read", "50222\n", 0644, 0},
		{"empty", "", 0600, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := projectState(t, stateRoot(t), "000000000001")
			writeRecord(t, dir, tc.text, tc.mode)
			var notices bytes.Buffer
			got, err := readRecords(dir, make(map[int]bool), &notices)
			if err != nil || got != tc.want || (notices.Len() != 0) != (tc.want == 0) {
				t.Fatalf("read = %d, %v, %s, want %d", got, err, &notices, tc.want)
			}
		})
	}
}

func TestUnsafeRecordsAndPaths(t *testing.T) {
	root := stateRoot(t)
	dir := projectState(t, root, "000000000001")
	other := projectState(t, root, "000000000002")
	writeRecord(t, other, "50222\n", 0600)
	target := filepath.Join(other, recordName)
	path := filepath.Join(dir, recordName)
	for _, create := range []func() error{
		func() error { return os.Symlink(target, path) },
		func() error { return unix.Mkfifo(path, 0600) },
		func() error { return os.Mkdir(path, 0700) },
	} {
		if err := create(); err != nil {
			t.Fatal(err)
		}
		var notices bytes.Buffer
		got, err := readRecords(dir, make(map[int]bool), &notices)
		if got != 0 || err != nil || !strings.Contains(notices.String(), path) {
			t.Fatalf("unsafe record accepted: %d, %v, %s", got, err, &notices)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(root, "000000000003")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if _, err := readRecords(link, make(map[int]bool), io.Discard); err == nil {
		t.Fatal("accepted symlinked project state")
	}
	if _, err := readRecords(filepath.Join(link, filepath.Base(dir)), make(map[int]bool), io.Discard); err == nil {
		t.Fatal("accepted symlinked state ancestor")
	}
	var notices bytes.Buffer
	if got, err := readRecords(dir, make(map[int]bool), &notices); got != 0 || err != nil || !strings.Contains(notices.String(), link) {
		t.Fatalf("unsafe sibling: %d, %v, %s", got, err, &notices)
	}
	if err := os.Chmod(other, 0770); err != nil {
		t.Fatal(err)
	}
	reserved := make(map[int]bool)
	notices.Reset()
	if _, err := readRecords(dir, reserved, &notices); err != nil || reserved[50222] || !strings.Contains(notices.String(), other) {
		t.Fatalf("writable sibling: %v, %v, %s", reserved, err, &notices)
	}
	if _, err := readRecords(other, reserved, io.Discard); err == nil {
		t.Fatal("accepted writable project state")
	}
}

func TestSearchOnlyStateAncestor(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory permissions")
	}
	ancestor := filepath.Join(stateRoot(t), "search-only")
	projects := filepath.Join(ancestor, "state", "projects")
	if err := os.MkdirAll(projects, 0700); err != nil {
		t.Fatal(err)
	}
	dir := projectState(t, projects, "000000000001")
	writeRecord(t, dir, "62000\n", 0600)
	if err := os.Chmod(ancestor, 0111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(ancestor, 0700); err != nil {
			t.Error(err)
		}
	})
	port, err := readRecords(dir, make(map[int]bool), io.Discard)
	if err != nil || port != 62000 {
		t.Fatalf("read through search-only ancestor = %d, %v", port, err)
	}
	if err := storeRecord(t.Context(), dir, 62001, io.Discard); err != nil {
		t.Fatal(err)
	}
	assertRecord(t, dir, "62001\n")
}

func TestStoreRecordWithRestrictiveUmask(t *testing.T) {
	dir := projectState(t, stateRoot(t), "000000000001")
	mask := unix.Umask(0400)
	defer unix.Umask(mask)
	if err := storeRecord(t.Context(), dir, 62000, io.Discard); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, recordName))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("record metadata = %v, %v", info, err)
	}
	assertRecord(t, dir, "62000\n")
}

func TestStoreRecord(t *testing.T) {
	dir := projectState(t, stateRoot(t), "000000000001")
	path := filepath.Join(dir, recordName)
	store := func(ctx context.Context, port int) error {
		return storeRecord(ctx, dir, port, io.Discard)
	}
	if err := store(t.Context(), 62000); err != nil {
		t.Fatal(err)
	}
	assertRecord(t, dir, "62000\n")
	before, err := os.Stat(path)
	if err != nil || before.Mode().Perm() != 0600 {
		t.Fatalf("first write: %v, %v", before, err)
	}
	if err := store(t.Context(), 62000); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || before.ModTime() != after.ModTime() {
		t.Fatalf("rewrote unchanged record: %v, %v", after, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := store(ctx, 62001); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write: %v", err)
	}
	assertRecord(t, dir, "62000\n")
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatalf("cancelled write left staging files: %v, %v", files, err)
	}
	if err := store(t.Context(), 62001); err != nil {
		t.Fatal(err)
	}
	assertRecord(t, dir, "62001\n")
	after, err = os.Stat(path)
	if err != nil || os.SameFile(before, after) {
		t.Fatalf("updated the old file in place: %v, %v", after, err)
	}
}
