package wrapper

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestWrongHomeUntouched(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	id := fmt.Sprint(os.Getuid())
	passwd := fmt.Sprintf("jailbox:x:%s:%s::%s:/bin/sh\n", id, id, dir)
	if err := configureUser(passwd, id); err == nil || !strings.Contains(err.Error(), "expected /home/jailbox") {
		t.Fatal(err)
	}
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0700 {
		t.Fatal("unexpected home modified", err)
	}
}

func TestSelectID(t *testing.T) {
	const passwd = "root:x:0:0:root:/root:/bin/sh\nnode:x:1000:1000::/home/node:/bin/sh\n"
	const group = "root:x:0:\noccupied:x:1001:\n"
	for preferred, want := range map[string]string{"1000": "1002", "1001": "1002", "1234": "1234", "0": "1002", "999999": "1002", "$(false)": "1002", "01234": "1002", "60000": "60000", "99": "99"} {
		if id, err := selectID(preferred, passwd, group); err != nil || id != want {
			t.Fatal(preferred, id, err)
		}
	}
	var full strings.Builder
	for i := 1000; i <= 60000; i++ {
		fmt.Fprintf(&full, "user%d:x:%d:\n", i, i)
	}
	for _, tc := range [][3]string{{passwd, full.String(), "no available"}, {"jailbox:x:42:42::/:/bin/bash", group, "UID 42"}, {passwd, "jailbox:x:42:", "managed group"}} {
		if _, err := selectID("1000", tc[0], tc[1]); err == nil || !strings.Contains(err.Error(), tc[2]) {
			t.Fatal(err)
		}
	}
}

func TestPackageFailures(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if err := packages(); err == nil || !strings.Contains(err.Error(), "no supported package manager") {
		t.Fatal(err)
	}
	for _, manager := range []string{"yum", "dnf", "apk", "apt-get"} {
		path := dir + "/" + manager
		if err := os.WriteFile(path, []byte("#!/bin/sh\nexit 42\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := packages(); err == nil || !strings.Contains(err.Error(), manager+": exit status 42") {
			t.Fatal(err)
		}
	}
}

func TestInstallTree(t *testing.T) {
	for _, mode := range []os.FileMode{0755, 0644} {
		dir := t.TempDir()
		src, dst := dir+"/source", dir+"/dest"
		for _, path := range []string{src + "/nested", src + "/empty", dst + "/nested"} {
			if err := os.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dst, 0750); err != nil {
			t.Fatal(err)
		}
		for path, data := range map[string]string{src + "/nested/.data": "new", dst + "/nested/.data": "old", dst + "/nested/unrelated": "preserve"} {
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, 0600); err != nil {
				t.Fatal(err)
			}
		}
		root := dir + "/shared"
		if err := os.Symlink(dst, root); err != nil {
			t.Fatal(err)
		}
		if err := installTree(src, root, mode); err != nil {
			t.Fatal(err)
		}
		for path, want := range map[string]os.FileMode{"": 0750, "/nested": 0755, "/empty": 0755, "/nested/.data": mode, "/nested/unrelated": 0600} {
			if info, err := os.Stat(dst + path); err != nil || info.Mode().Perm() != want {
				t.Fatal(path, info, err)
			}
		}
		for path, want := range map[string]string{"/nested/.data": "new", "/nested/unrelated": "preserve"} {
			if data, err := os.ReadFile(dst + path); err != nil || string(data) != want {
				t.Fatal(path, err)
			}
		}
		if err := os.Symlink(dst+"/nested", dst+"/redirect"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(src+"/redirect", 0700); err != nil {
			t.Fatal(err)
		}
		if installTree(src, root, mode) == nil {
			t.Fatal("followed directory symlink below shared root")
		}
		if err := os.Remove(src + "/redirect"); err != nil {
			t.Fatal(err)
		}
		for _, target := range []string{src, dst} {
			if err := os.Symlink(dst+"/nested/unrelated", target+"/link"); err != nil {
				t.Fatal(err)
			}
			if target == dst {
				if err := os.WriteFile(src+"/link", nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if installTree(src, dst, mode) == nil {
				t.Fatal("accepted link")
			}
			if err := os.Remove(target + "/link"); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Mkdir(dst+"/link", 0700); err != nil {
			t.Fatal(err)
		}
		if installTree(src, dst, mode) == nil {
			t.Fatal("accepted directory collision")
		}
	}
}

func TestPortalMountPoint(t *testing.T) {
	path := t.TempDir() + "/portal"
	if err := checkPortal(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0755); err != nil {
		t.Fatal(err)
	}
	if err := checkPortal(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+"/file", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, path+"/link"); err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"file", "link"} {
		if err := checkPortal(path + "/" + entry); err == nil || !strings.Contains(err.Error(), "/portal") {
			t.Errorf("accepted %s: %v", entry, err)
		}
	}
}
