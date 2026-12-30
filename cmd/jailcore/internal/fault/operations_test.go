//go:build jailbox_matrix

package fault_test

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/fault"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/gitrelay"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podmantest"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/resources"
	"golang.org/x/sys/unix"
)

func TestTargetedFailures(t *testing.T) {
	t.Setenv("LIFECYCLE_FAIL_REMOVE", "true")
	t.Setenv("LIFECYCLE_FAIL_HOME_INSPECT", "home")
	t.Setenv("LIFECYCLE_FAIL_SSH", "true")
	if fault.SSHReady() == nil {
		t.Fatal("missed readiness failure")
	}
	t.Setenv("PATH", t.TempDir())
	if err := (podman.CLI{}).Stream(t.Context(), io.Discard, io.Discard, "rm", "-f", "dev"); err == nil || err.Error() != "matrix removal failure" {
		t.Fatal(err)
	}
	engine := podmantest.Engine{Run: func(args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "volume exists home":
			return nil, nil
		case "volume inspect other":
			return []byte(`[{"Name":"other"}]`), nil
		case "network inspect home":
			return []byte(`[{"Name":"home"}]`), nil
		default:
			t.Fatalf("unexpected backend call: %q", args)
			return nil, nil
		}
	}}
	if podman.Inspect(t.Context(), engine, io.Discard, "volume", "home")["home"].Error == "" {
		t.Fatal("missed home inspection failure")
	}
	for kind, name := range map[string]string{"volume": "other", "network": "home"} {
		if podman.Inspect(t.Context(), engine, io.Discard, kind, name)[name].Data == nil {
			t.Fatal(kind, name)
		}
	}
	if err := fault.Stream([]string{"volume", "rm", "home"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LIFECYCLE_READONLY", "true")
	t.Setenv("CONVERGENCE_ENGINE", "fixture")
	t.Setenv("SETUP_TEST_MV_FAILURE", "after")
	reject := func() error { t.Fatal("observer executed a mutation"); return nil }
	for name, err := range map[string]error{
		"podman build":             fault.Stream([]string{"build"}),
		"setup-execution":          fault.Do("setup-execution", reject),
		"setup-record-publication": fault.Do("setup-record-publication", reject),
	} {
		if err == nil || err.Error() != "read-only observer attempted mutation: "+name {
			t.Error(name, err)
		}
	}
}

func TestPrivateStaging(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, args := range [][]string{{"init", "--template=", "-b", "main"}, {"-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-m", "base"}} {
		if out, err := exec.Command(git, append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%s %v", out, err)
		}
	}
	checkout, err := gitrelay.DetectCheckout(t.Context(), git, root)
	if err != nil || checkout == nil {
		t.Fatal(checkout, err)
	}
	for _, role := range []string{"unpublished-clone", "ssh-allocation"} {
		for _, mode := range []string{"before", "after", "barrier"} {
			t.Run(role+"/"+mode, func(t *testing.T) {
				dir, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				if err = os.Chmod(dir, 0700); err != nil {
					t.Fatal(err)
				}
				trace := dir + "/events"
				if err = os.WriteFile(trace, nil, 0600); err != nil {
					t.Fatal(err)
				}
				t.Setenv("LIFECYCLE_EVENTS", trace)
				t.Setenv("LIFECYCLE_FAULT_AT", "1")
				t.Setenv("LIFECYCLE_FAULT_MODE", mode)
				final, pattern, child := dir+"/clone", dir+"/.gitrelay-*", "/.git"
				run := func() error { return gitrelay.CreateClone(t.Context(), git, *checkout, final, nil) }
				if role == "ssh-allocation" {
					final, pattern, child = dir+"/ssh-generation", dir+"/.ssh-generation.*", "/server"
					run = func() error {
						return resources.New(nil, func(*exec.Cmd) error { panic("key generation before publication barrier") }, io.Discard).CreateSSH(t.Context(), resources.Credentials{Dir: dir, Host: "box", Port: "50222", User: "jailbox"})
					}
				}
				if mode == "barrier" {
					ready, release := dir+"/ready", dir+"/release"
					t.Setenv("LIFECYCLE_READY", ready)
					t.Setenv("LIFECYCLE_RELEASE", release)
					for _, path := range []string{ready, release} {
						if err = unix.Mkfifo(path, 0600); err != nil {
							t.Fatal(err)
						}
					}
					go func() {
						data, e := os.ReadFile(ready)
						if e != nil || string(data) != "ready\n" {
							t.Error(string(data), e)
						}
						paths, e := filepath.Glob(pattern)
						if e != nil || len(paths) != 1 {
							t.Error(paths, e)
						} else {
							_, e = os.Stat(paths[0] + child)
							if role == "unpublished-clone" && e != nil || role == "ssh-allocation" && !os.IsNotExist(e) {
								t.Error("wrong staging boundary", e)
							}
						}
						if _, e = os.Stat(final); !os.IsNotExist(e) {
							t.Error("published early", e)
						}
						if e = os.WriteFile(release, []byte("release\n"), 0600); e != nil {
							t.Error(e)
						}
					}()
				}
				done := make(chan error, 1)
				go func() { done <- run() }()
				select {
				case e := <-done:
					if e == nil {
						t.Fatal("fault succeeded")
					}
				case <-time.After(10 * time.Second):
					t.Fatal("staging barrier stalled")
				}
				data, err := os.ReadFile(trace)
				if err != nil || !strings.HasPrefix(string(data), "resource "+role+"\n") {
					t.Fatal(string(data), err)
				}
				if _, err = os.Stat(final); !os.IsNotExist(err) {
					t.Fatal("failed operation published", err)
				}
				if paths, err := filepath.Glob(pattern); err != nil || len(paths) != 0 {
					t.Fatal("staging leaked", paths, err)
				}
			})
		}
	}
}

func TestReviewRemoteCreation(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	for _, mode := range []string{"before", "after", "barrier"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			if err := exec.Command(git, "init", "--template=", dir).Run(); err != nil {
				t.Fatal(err)
			}
			trace := dir + "/events"
			t.Setenv("LIFECYCLE_EVENTS", trace)
			t.Setenv("LIFECYCLE_FAULT_AT", "1")
			t.Setenv("LIFECYCLE_FAULT_MODE", mode)
			t.Setenv("LIFECYCLE_READY", dir+"/ready")
			t.Setenv("LIFECYCLE_RELEASE", dir+"/release")
			for _, path := range []string{trace, dir + "/release"} {
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			remote := gitrelay.ReviewRemote{Name: "jailbox", Address: "jailbox::0123456789ab"}
			if _, err := gitrelay.RegisterReviewRemote(t.Context(), git, dir, remote); err == nil {
				t.Fatal("registration succeeded")
			}
			data, err := os.ReadFile(trace)
			if err != nil || string(data) != "resource review-remote-creation\n" {
				t.Fatal(string(data), err)
			}
			got, err := exec.Command(git, "-C", dir, "remote").Output()
			if err != nil || mode == "before" && len(got) != 0 || mode != "before" && string(got) != "jailbox\n" {
				t.Fatal(string(got), err)
			}
			if mode == "barrier" {
				if data, err := os.ReadFile(dir + "/ready"); err != nil || string(data) != "ready\n" {
					t.Fatal(string(data), err)
				}
			}
		})
	}
}
