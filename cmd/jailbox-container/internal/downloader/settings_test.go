package downloader

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

var enable = []string{"enable", "http://10.0.0.2:8888"}
var disable = []string{"disable"}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func write(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}
func apply(t *testing.T, args []string) {
	t.Helper()
	if err := Sync(args, false); err != nil {
		t.Fatal(err)
	}
	if err := Sync(args, true); err != nil {
		t.Fatal(err)
	}
}

func TestDownloader(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	for _, args := range [][]string{nil, {"enable"}, {"unknown"}, {"enable", ""}} {
		if Sync(args, false) == nil {
			t.Fatal(args)
		}
	}
	apply(t, disable)
	if err := Sync(enable, true); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	apply(t, enable)
	if err := Sync(disable, true); !errors.Is(err, ErrStale) {
		t.Fatal(err)
	}
	for name, content := range map[string]string{".curlrc": "proxy = \"http://10.0.0.2:8888\"", ".wgetrc": "use_proxy = on\nhttp_proxy = http://10.0.0.2:8888\nhttps_proxy = http://10.0.0.2:8888"} {
		path := dir + "/" + name
		want := "# >>> jailbox managed proxy >>>\n" + content + "\n# <<< jailbox managed proxy <<<\n"
		before, err := os.Stat(path)
		if err != nil || before.Mode().Perm() != 0600 || read(t, path) != want {
			t.Fatal(name, err)
		}
		apply(t, enable)
		if after, err := os.Stat(path); err != nil || !os.SameFile(before, after) || read(t, path) != want {
			t.Fatal("rewrote correct settings")
		}
	}
	apply(t, disable)
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	path := dir + "/.curlrc"
	write(t, path, "user\n", 0644)
	apply(t, disable)
	if read(t, path) != "user\n" {
		t.Fatal("unmanaged file changed")
	}
	apply(t, enable)
	if !strings.HasPrefix(read(t, path), "user\n\n# >>>") {
		t.Fatal("missing separator")
	}
	block := begin + "\nobsolete\n" + end + "\n"
	write(t, path, "before\n"+block+block+"tail", 0644)
	apply(t, disable)
	if read(t, path) != "before\ntail" {
		t.Fatal("lost user content")
	}
}

func TestUnsafePair(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	first, second := dir+"/.curlrc", dir+"/.wgetrc"
	write(t, first, "user", 0600)
	for _, data := range []string{begin + "\ntail", end, begin + "\n" + begin + "\n" + end} {
		write(t, second, data, 0600)
		if Sync(enable, false) == nil || read(t, first) != "user" || read(t, second) != data {
			t.Fatal(data)
		}
	}
	target := dir + "/target"
	write(t, target, "original", 0600)
	for _, link := range []func(string, string) error{os.Symlink, os.Link} {
		if err := os.Remove(second); err != nil {
			t.Fatal(err)
		}
		if err := link(target, second); err != nil {
			t.Fatal(err)
		}
		if Sync(enable, false) == nil || Sync(disable, true) == nil || read(t, target) != "original" || read(t, first) != "user" {
			t.Fatal("unsafe link")
		}
	}
}

func TestPartialUpdate(t *testing.T) {
	if len(os.Args) == 5 && os.Args[2] == "--" {
		t.Setenv("HOME", os.Args[4])
		action := os.Args[3]
		args := enable
		if action == "disable" {
			args = disable
		}
		err := syncFiles(args, false, func(from, to string) error {
			if err := os.Rename(from, to); err != nil {
				return err
			}
			return syscall.Kill(os.Getpid(), syscall.SIGKILL)
		})
		t.Fatal("expected interruption", err)
	}
	for _, args := range [][]string{enable, disable} {
		for _, fault := range []string{"first", "second", "kill"} {
			t.Run(args[0]+"/"+fault, func(t *testing.T) {
				dir := t.TempDir()
				t.Setenv("HOME", dir)
				curl, wget := dir+"/.curlrc", dir+"/.wgetrc"
				write(t, curl, "curl-user\n", 0600)
				write(t, wget, "wget-user\n", 0640)
				apply(t, []string{"enable", "http://old:8888"})
				before, other := read(t, curl), read(t, wget)
				if fault == "kill" {
					cmd := exec.Command(os.Args[0], "-test.run=^TestPartialUpdate$", "--", args[0], dir)
					var exit *exec.ExitError
					if err := cmd.Run(); !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
						t.Fatal(err)
					}
				} else {
					err := syncFiles(args, false, func(from, to string) error {
						if fault == "first" || to == wget {
							return os.ErrPermission
						}
						return os.Rename(from, to)
					})
					if !errors.Is(err, os.ErrPermission) {
						t.Fatal(err)
					}
				}
				if (read(t, curl) == before) != (fault == "first") || read(t, wget) != other {
					t.Fatal("wrong partial state")
				}
				if files, err := filepath.Glob(dir + "/.jailbox-proxy.*"); err != nil || len(files) != 0 {
					t.Fatal(files, err)
				}
				apply(t, args)
				apply(t, args)
				for path, mode := range map[string]os.FileMode{curl: 0600, wget: 0640} {
					data := read(t, path)
					info, err := os.Stat(path)
					if err != nil || info.Mode().Perm() != mode || !strings.HasPrefix(data, filepath.Base(path)[1:5]+"-user\n") || strings.Contains(data, "old") || strings.Contains(data, enable[1]) != (args[0] == "enable") || strings.Count(data, begin) > 1 {
						t.Fatal(path, data, err)
					}
				}
			})
		}
	}
}
