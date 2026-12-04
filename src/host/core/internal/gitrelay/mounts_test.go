package gitrelay

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestCloneMountPreparationAndReceipt(t *testing.T) {
	host, clone, generation := t.TempDir(), t.TempDir(), t.TempDir()
	for _, dir := range []string{filepath.Join(host, "lane"), filepath.Join(host, "work"), filepath.Join(host, "review-dir"), filepath.Join(clone, "work"), filepath.Join(clone, ".git")} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{filepath.Join(host, "work", "host-only"), filepath.Join(host, "hidden"), filepath.Join(clone, "work", "present")} {
		if err := os.WriteFile(file, []byte("fixture"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	records := "root\tfalse\nrw\twork\nro\twork/present\nro\twork/host-only\nro\twork/missing\nrw\tlane\n" +
		"hidden\thidden\nhidden\treserved\nreview\treview-dir\nanchor\texplicit-anchor\nautomatic-anchor\tautomatic-input\n"
	run := func(action, input string) (string, string, error) {
		t.Helper()
		var out, diagnostics bytes.Buffer
		err := ResolveCloneMounts(action, host, clone, generation, "normal", strings.NewReader(input), &out, &diagnostics)
		return out.String(), diagnostics.String(), err
	}
	want := "root\tfalse\nro\twork/present\nrw\t.git\nrw\tlane\nrw\twork\n"
	if out, diag, err := run("prepare", records); err != nil || out != want || !strings.Contains(diag, "'work/missing' is absent from both checkouts") || !strings.Contains(diag, "'explicit-anchor' is absent from both checkouts") || !strings.Contains(diag, "'reserved' is absent from both checkouts") || strings.Contains(diag, "automatic-input") {
		t.Fatalf("prepare: %q %q %v", out, diag, err)
	}
	for _, path := range []string{"work/host-only", "work/missing", "review-dir", "automatic-input", "explicit-anchor"} {
		if _, err := os.Lstat(filepath.Join(clone, path)); !os.IsNotExist(err) {
			t.Fatalf("created an ordinary placeholder: %s", path)
		}
	}
	if info, err := os.Stat(filepath.Join(clone, "lane")); err != nil || !info.IsDir() {
		t.Fatal("known writable directory was not prepared")
	}
	expectMissing(t, filepath.Join(clone, "hidden"))
	expectMissing(t, filepath.Join(clone, "reserved"))
	if out, _, err := run("save", records); err != nil || out != want {
		t.Fatalf("save: %q %v", out, err)
	}
	receipt := filepath.Join(generation, "project-mounts")
	if info, err := os.Stat(receipt); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("receipt must be private")
	}
	if err := os.WriteFile(filepath.Join(clone, "work", "missing"), []byte("now present"), 0644); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run("restore", records); err != nil || out != want {
		t.Fatalf("restore changed original inventory: %q %v", out, err)
	}
	if err := os.Remove(filepath.Join(clone, "work", "present")); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run("resume", records); err == nil || out != "" {
		t.Fatalf("resume accepted missing recorded source: %q %v", out, err)
	}
	if err := os.Chmod(receipt, 0644); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run("restore", records); err == nil || out != "" {
		t.Fatal("nonprivate receipt accepted")
	}
	if err := os.Chmod(receipt, 0600); err != nil {
		t.Fatal(err)
	}
	// An incompatible receipt must never publish even partial mount records.
	if err := os.WriteFile(receipt, []byte("root\tfalse\nro\tunlisted\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if out, _, err := run("restore", records); err == nil || out != "" {
		t.Fatalf("restore accepted unlisted mount: %q %v", out, err)
	}
}

func TestCloneMountsSkipAbsentDescendants(t *testing.T) {
	host, clone, generation := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(clone, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(host, "config", "settings"), 0755); err != nil {
		t.Fatal(err)
	}
	// The clone has a different ordinary file type at this pathname. A
	// descendant is absent; preparation must not replace the existing file.
	parent := filepath.Join(clone, "config")
	if err := os.WriteFile(parent, []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ input, want string }{
		{"root\ttrue\nreview\tconfig/settings\n", "root\ttrue\n"},
		{"root\ttrue\nro\tconfig/settings\n", "root\ttrue\n"},
		{"root\tfalse\nrw\tconfig/settings\n", "root\tfalse\nrw\t.git\n"},
	} {
		for _, action := range []string{"prepare", "save"} {
			var out, diagnostics bytes.Buffer
			if err := ResolveCloneMounts(action, host, clone, generation, "normal", strings.NewReader(tc.input), &out, &diagnostics); err != nil {
				t.Fatalf("%s blocked by an absent descendant: %v", action, err)
			}
			if out.String() != tc.want {
				t.Fatalf("%s produced an unexpected mount: %q", action, out.String())
			}
		}
	}

	// Hidden publication names need no clone source. Recorded ordinary
	// mount sources cannot be skipped when restarting.
	var out, diagnostics bytes.Buffer
	input := "root\ttrue\nhidden\tconfig/settings\n"
	err := ResolveCloneMounts("prepare", host, clone, generation, "normal", strings.NewReader(input), &out, &diagnostics)
	if err != nil || out.String() != "root\ttrue\n" {
		t.Fatalf("hidden publication name required a mount: %q %v", out.String(), err)
	}
	out.Reset()
	if err := ResolveCloneMounts("save", host, clone, generation, "normal", strings.NewReader(input), &out, &diagnostics); err != nil || out.String() != "root\ttrue\n" {
		t.Fatal("hidden path unexpectedly required at save")
	}
	out.Reset()
	recorded := "root\ttrue\nro\tconfig/settings\n"
	if err := os.WriteFile(filepath.Join(generation, "project-mounts"), []byte(recorded), 0600); err != nil {
		t.Fatal(err)
	}
	err = ResolveCloneMounts("resume", host, clone, generation, "normal", strings.NewReader(recorded), &out, &diagnostics)
	if err == nil || !strings.Contains(err.Error(), "stop and relaunch") || out.Len() != 0 {
		t.Fatalf("restart accepted a missing recorded source: %q %v", out.String(), err)
	}
	if data, err := os.ReadFile(parent); err != nil || string(data) != "fixture" {
		t.Fatal("preparation changed the parent file")
	}
}

func TestCloneMountSourceRequiresOrdinaryFileOrDirectory(t *testing.T) {
	host, clone, generation := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(clone, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(clone, "regular"), []byte("fixture"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("regular", filepath.Join(clone, "alias")); err != nil {
		t.Fatal(err)
	}
	var out, diagnostics bytes.Buffer
	input := "root\ttrue\nreview\talias\n"
	if err := ResolveCloneMounts("prepare", host, clone, generation, "normal", strings.NewReader(input), &out, &diagnostics); err != nil {
		t.Fatalf("pathname-only rule unexpectedly rejected: %v", err)
	}
	if err := unix.Mkfifo(filepath.Join(clone, "fifo"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"alias", "fifo"} {
		out.Reset()
		if err := ResolveCloneMounts("prepare", host, clone, generation, "normal", strings.NewReader(input+"ro\t"+path+"\n"), &out, &diagnostics); err == nil || !strings.Contains(err.Error(), "jailbox maintain") || out.Len() != 0 {
			t.Fatalf("unsafe mount source %s accepted or recovery advice absent", path)
		}
	}
}
