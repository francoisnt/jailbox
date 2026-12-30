package projectpermissions

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/francoisnt/jailbox/internal/pathpolicy"
	"golang.org/x/sys/unix"
)

type checkout struct {
	t    testing.TB
	path string
	git  string
}

func newCheckout(t testing.TB) checkout {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	c := checkout{t, t.TempDir(), git}
	c.run("init", "-q", "-b", "main")
	c.run("config", "user.name", "Permissions Fixture")
	c.run("config", "user.email", "fixture@example.invalid")
	c.run("config", "core.excludesFile", os.DevNull)
	return c
}

func (c checkout) command(args ...string) ([]byte, error) {
	cmd := exec.Command(c.git, args...)
	cmd.Dir = c.path
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	return cmd.CombinedOutput()
}

func (c checkout) run(args ...string) {
	c.t.Helper()
	if output, err := c.command(args...); err != nil {
		c.t.Fatalf("git %v: %s: %v", args, output, err)
	}
}

func (c checkout) write(name, contents string, mode os.FileMode) {
	c.t.Helper()
	path := filepath.Join(c.path, name)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		c.t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		c.t.Fatal(err)
	}
}

func (c checkout) assertMode(name string, want os.FileMode) {
	c.t.Helper()
	info, err := os.Stat(filepath.Join(c.path, name))
	if err != nil {
		c.t.Fatal(err)
	}
	if info.Mode().Perm() != want {
		c.t.Errorf("%q mode %04o, want %04o", name, info.Mode().Perm(), want)
	}
}

func (c checkout) apply(policy pathpolicy.PathPolicy) {
	c.t.Helper()
	var diagnostics bytes.Buffer
	if err := reconcile(c.git, c.path, policy, &diagnostics); err != nil || diagnostics.Len() != 0 {
		c.t.Fatalf("reconciliation: %v (%s)", err, &diagnostics)
	}
}

func TestPermissionsAndGitUpdates(t *testing.T) {
	for _, mask := range []int{0022, 0002} {
		t.Run(fmt.Sprintf("%04o", mask), func(t *testing.T) {
			oldMask := unix.Umask(mask)
			defer unix.Umask(oldMask)
			c := newCheckout(t)
			c.write(".gitignore", "ignored/\n", 0644)
			c.write("protected", "base\n", 0755)
			c.write("lane/private/reopen/new\nfile", "nested\n", 0444)
			c.write("lane/private/nested", "nested\n", 0664)
			c.write("review", "review\n", 0444)
			c.write("alias/victim", "replaced directory\n", 0644)
			c.write("replaced", "replaced file\n", 0644)
			c.write("ignored/tracked", "tracked despite ignore\n", 0644)
			c.run("add", ".")
			c.run("add", "-f", "ignored/tracked")
			c.run("commit", "-qm", "base")
			c.write("ignored/untracked/value", "ignored\n", 0644)
			c.write("hidden", "ordinary local path\n", 0444)
			c.write("no-access", "restore owner write\n", 0000)
			outside := t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "victim"), nil, 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(c.path, "alias/victim")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(c.path, "alias")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(c.path, "alias")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(c.path, "replaced")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Join(outside, "victim"), filepath.Join(c.path, "replaced")); err != nil {
				t.Fatal(err)
			}
			if err := unix.Mkfifo(filepath.Join(c.path, "pipe"), 0600); err != nil {
				t.Fatal(err)
			}
			policy := pathpolicy.PathPolicy{
				Writable: []string{"lane", "lane/private/reopen", "hidden", "no-access"},
				ReadOnly: []string{"lane/private"}, Review: []string{"review"},
				Hidden: []string{"hidden"}, Anchors: []string{"lane/private/reopen"},
			}
			c.apply(policy)
			for name, mode := range map[string]os.FileMode{
				"protected": 0555, "lane/private/nested": 0464, "lane/private/reopen/new\nfile": 0644,
				"review": 0644, "ignored/untracked/value": 0644, "ignored/tracked": 0444, "hidden": 0644,
				"no-access": 0200, "pipe": 0600, "alias/victim": 0644, "replaced": 0644, "lane": 0755,
			} {
				c.assertMode(name, mode)
			}
			if f, err := os.OpenFile(filepath.Join(c.path, "protected"), os.O_WRONLY, 0); err == nil {
				f.Close()
				if os.Geteuid() != 0 {
					t.Fatal("protected file accepted an in-place edit")
				}
			} else if !errors.Is(err, os.ErrPermission) {
				t.Fatal(err)
			}
			for _, name := range []string{"alias", "replaced"} {
				if err := os.Remove(filepath.Join(c.path, name)); err != nil {
					t.Fatal(err)
				}
			}
			c.run("restore", "alias/victim", "replaced")
			// Ordinary Git can replace protected files. A conflicting path
			// stays writable even when launch reapplies the policy.
			c.run("switch", "-qc", "other")
			if err := os.Remove(filepath.Join(c.path, "protected")); err != nil {
				t.Fatal(err)
			}
			c.write("protected", "other\n", 0755)
			c.run("commit", "-qm", "other", "--", "protected")
			c.run("switch", "-q", "main")
			c.write("protected", "main\n", 0755)
			c.run("commit", "-qm", "main", "--", "protected")
			if output, err := c.command("merge", "other"); err == nil || !bytes.Contains(output, []byte("CONFLICT")) {
				t.Fatalf("expected an ordinary Git conflict: %v, %s", err, output)
			}
			c.apply(policy)
			c.assertMode("protected", 0777&^os.FileMode(mask))
			c.write("protected", "resolved\n", 0755)
			c.run("add", "protected")
			c.run("commit", "-qm", "resolve conflict")
			c.apply(policy)
			c.assertMode("protected", 0555)
			first, err := os.Stat(filepath.Join(c.path, "protected"))
			if err != nil {
				t.Fatal(err)
			}
			c.apply(policy)
			second, err := os.Stat(filepath.Join(c.path, "protected"))
			if err != nil || first.Sys().(*syscall.Stat_t).Ctim != second.Sys().(*syscall.Stat_t).Ctim {
				t.Fatalf("unchanged reconciliation modified the inode status time: %v", err)
			}
			policy.RootWritable = true
			c.apply(policy)
			c.assertMode("protected", 0755)
			c.assertMode("ignored/untracked/value", 0644)

			policy.RootWritable = false
			c.apply(policy)
			c.run("reset", "--hard", "HEAD")
			c.run("restore", "--source=HEAD^", "--", "protected")
			c.run("stash", "push", "--", "protected")
			c.run("stash", "pop")
			c.apply(policy)
			c.assertMode("protected", (0777&^os.FileMode(mask))&^0200)
		})
	}
}

func TestUnavailableConflictListLeavesFilesWritable(t *testing.T) {
	c := newCheckout(t)
	c.write("protected", "local\n", 0444)
	fake := filepath.Join(t.TempDir(), "git")
	script := "#!/bin/sh\ncase \"$*\" in *--unmerged*) exit 1;; esac\nexec \"" + c.git + "\" \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	var diagnostic bytes.Buffer
	if err := reconcile(fake, c.path, pathpolicy.PathPolicy{}, &diagnostic); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diagnostic.String(), "could not inspect Git conflicts") {
		t.Fatalf("missing conflict warning: %q", diagnostic.String())
	}
	c.assertMode("protected", 0644)
}

func TestInventoryDoesNotRunConfiguredFSMonitor(t *testing.T) {
	c := newCheckout(t)
	c.write("protected", "local\n", 0644)
	c.run("add", "protected")
	c.run("commit", "-qm", "base")
	c.write(".git/monitor", "#!/bin/sh\n: > .git/monitor-ran\nprintf 'fixture-token\\0'\n", 0755)
	c.run("config", "core.fsmonitor", "./.git/monitor")
	c.run("config", "core.untrackedCache", "true")
	c.run("status", "--porcelain")
	marker := filepath.Join(c.path, ".git", "monitor-ran")
	if err := os.Remove(marker); err != nil {
		t.Fatalf("the configured test monitor did not run: %v", err)
	}
	c.apply(pathpolicy.PathPolicy{})
	if _, err := os.Lstat(marker); !os.IsNotExist(err) {
		t.Fatalf("inventory ran the configured monitor or could not check its marker: %v", err)
	}
	c.assertMode("protected", 0444)
}

func TestInventoryLeavesNestedCheckoutsAlone(t *testing.T) {
	c := newCheckout(t)
	c.run("init", "-q", "nested")
	c.write("nested/file", "nested data\n", 0644)
	source := newCheckout(t)
	source.write("file", "submodule data\n", 0644)
	source.run("add", "file")
	source.run("commit", "-qm", "base")
	c.run("-c", "protocol.file.allow=always", "submodule", "add", "-q", source.path, "module")
	if err := os.Chmod(filepath.Join(c.path, "module/file"), 0644); err != nil {
		t.Fatal(err)
	}
	c.apply(pathpolicy.PathPolicy{})
	c.assertMode("nested/file", 0644)
	c.assertMode("module/file", 0644)
}

func BenchmarkReconcile(b *testing.B) {
	for _, count := range []int{100, 5000} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			c := newCheckout(b)
			c.write(".gitignore", "ignored/\n", 0644)
			for i := range count {
				dir := "protected"
				if i%10 == 0 {
					dir = "lane"
				}
				c.write(fmt.Sprintf("%s/%d", dir, i), "tracked\n", 0644)
			}
			for i := range 10000 {
				c.write(fmt.Sprintf("ignored/dependencies/%d", i), "ignored\n", 0644)
			}
			c.run("add", ".")
			c.run("commit", "-qm", "benchmark")
			policy := pathpolicy.PathPolicy{Writable: []string{"lane"}}
			for _, initial := range []bool{true, false} {
				name := "unchanged"
				if initial {
					name = "initial"
				}
				b.Run(name, func(b *testing.B) {
					c.apply(policy)
					b.ResetTimer()
					for range b.N {
						if initial {
							b.StopTimer()
							// Put the tracked files back into the mode Git
							// assigned them before measuring the next pass.
							for i := range count {
								if i%10 != 0 {
									path := filepath.Join(c.path, "protected", fmt.Sprint(i))
									if err := os.Chmod(path, 0644); err != nil {
										b.Fatal(err)
									}
								}
							}
							b.StartTimer()
						}
						if err := reconcile(c.git, c.path, policy, io.Discard); err != nil {
							b.Fatal(err)
						}
					}
				})
			}
		})
	}
}

func TestHookAndLaunchPermissions(t *testing.T) {
	c := newCheckout(t)
	c.write("file", "data", 0644)
	const header = "Git relay: hold\nPath rules (tab-separated records)\n"
	apply := func(records string, launch, wantPass bool, wantMode os.FileMode) {
		t.Helper()
		policy, run, err := permissionPolicy(strings.NewReader(header+records), launch)
		if err != nil || run != wantPass {
			t.Fatalf("records %q, launch %t: run %t, %v", records, launch, run, err)
		}
		if run {
			c.apply(policy)
		}
		c.assertMode("file", wantMode)
	}
	apply("root\ttrue\nro\tfile\n", false, true, 0444)
	apply("root\ttrue\n", false, false, 0444)
	apply("root\ttrue\nreview\tfile\nanchor\tother\nhidden\tsecret\n", false, false, 0444)
	apply("root\ttrue\n", true, true, 0644)
	apply("root\tfalse\nrw\tlane\n", false, true, 0444)
	for _, records := range []string{"", "root\ttrue\ninvalid\n"} {
		if _, _, err := permissionPolicy(strings.NewReader(header+records), false); err == nil {
			t.Errorf("accepted invalid policy %q", records)
		}
	}
}
