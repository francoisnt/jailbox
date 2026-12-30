package configuration

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestPhysical(t *testing.T) {
	root := physicalTemp(t)
	t.Chdir(root)
	for _, dir := range []string{"real/child", "bad\nname", "search", "blocked"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for dir, mode := range map[string]os.FileMode{"search": 0100, "blocked": 0400} {
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(dir, 0700) })
	}
	writeFile(t, "file", "")
	for link, target := range map[string]string{
		"alias": root + "/real/child", "chain": "alias", "real/link": "../alias",
		"dangling": "missing/../chain/new", "loop": "loop", "bad": "bad\nname",
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	gnu := false
	if runtime.GOOS == "linux" {
		version, err := exec.Command("realpath", "--version").Output()
		gnu = err == nil && strings.Contains(string(version), "GNU coreutils")
		if !gnu {
			t.Log("GNU realpath unavailable, using literal expectations only")
		}
	}
	for _, tc := range []struct {
		path, want string
		missing    bool
	}{
		{"real/child", "/real/child", false},
		{"real/link", "/real/child", false},
		{"chain/..", "/real", false},
		{"search", "/search", false},
		{"file", "/file", false},
		{"alias/new", "/real/child/new", true},
		{"missing/parent/new", "/missing/parent/new", true},
		{"missing/../chain/../new", "/real/new", true},
		{"dangling/tail", "/real/child/new/tail", true},
		{"missing/../alias", "", false},
		{"dangling", "", false},
		{"loop", "", true},
		{"file/../new", "", true},
		{"file/child", "", false},
		{"bad\nname", "", true},
		{"bad", "", true},
	} {
		got, err := physical("test", tc.path, tc.missing)
		if tc.want == "" {
			if err == nil {
				t.Errorf("%q unexpectedly resolved to %q", tc.path, got)
			}
			continue
		}
		if err != nil || got != root+tc.want {
			t.Errorf("%q = %q, %v, want %q", tc.path, got, err, root+tc.want)
		}
		if gnu {
			mode := "-e"
			if tc.missing {
				mode = "-m"
			}
			out, err := exec.Command("realpath", mode, "--", tc.path).Output()
			if err != nil || string(out) != got+"\n" {
				t.Errorf("realpath %s %q = %q, %v, Go got %q", mode, tc.path, out, err, got)
			}
		}
	}
	if err := boundary("missing", root, "state"); err == nil || !strings.Contains(err.Error(), "cannot resolve project for isolation checks") {
		t.Fatalf("missing project: %v", err)
	}
	if os.Geteuid() != 0 {
		for _, path := range []string{"blocked", "blocked/../new", "blocked/new"} {
			if _, err := physical("test", path, true); err == nil {
				t.Errorf("accepted unsearchable %q", path)
			}
		}
	}
}
