package resources

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/francoisnt/jailbox/host/core/internal/inventory"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
)

// Run each case in its own foreground process group. The Podman double
// signals the entire group while finishing its own cleanup.
func TestPodmanSignals(t *testing.T) {
	signals := []os.Signal{syscall.SIGINT, syscall.SIGHUP, syscall.SIGTERM}
	if len(os.Args) == 4 && os.Args[2] == "--" {
		op := os.Args[3]
		ctx, cancel := signal.NotifyContext(t.Context(), signals...)
		defer cancel()
		o := New(podman.CLI{}, (*exec.Cmd).Run, os.Stdout)
		var err error
		switch op {
		case "rollback-remove":
			signal.Ignore(signals...)
			err = o.RollbackRemove(ctx, inventory.Container("dev"))
		case "image-proxy":
			for _, path := range []string{"container/tinyproxy/Containerfile", "container/tinyproxy/tinyproxy.conf", "libexec/linux-amd64/jailbox-container"} {
				writeFixture(t, "context/"+path, "fixture", 0700)
			}
			err = o.ProxyImage(ctx, ProxyBuild{Release: "dev", Tag: "proxy", Root: "context"})
		case "start-development":
			err = o.StartDevelopment(ctx, "dev")
		case "probe":
			var data []byte
			data, err = o.probe(ctx, "dev")
			if string(data) != "handled\nfinished\n" {
				t.Fatal(string(data))
			}
		default:
			t.Fatal(op)
		}
		if err != nil {
			t.Fatal(err)
		}
		os.Exit(0)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Fatal(err)
	}
	program, err := os.ReadFile("../../../../../tests/fixtures/signalling-podman.py")
	if err != nil {
		t.Fatal(err)
	}
	for _, sig := range signals {
		for _, op := range []string{"start-development", "probe", "image-proxy", "rollback-remove"} {
			t.Run(fmt.Sprintf("%s/%v", op, sig), func(t *testing.T) {
				dir := t.TempDir()
				writeFixture(t, dir+"/podman", "#!"+python+" -I\n"+string(program), 0700)
				t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
				t.Setenv("TEST_SIGNAL", strconv.Itoa(int(sig.(syscall.Signal))))
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, self, "-test.run=^TestPodmanSignals$", "--", op)
				cmd.Dir = dir
				cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
				open := func(name string) *os.File {
					f, err := os.Create(filepath.Join(dir, name))
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { f.Close() })
					return f
				}
				cmd.Stdout, cmd.Stderr = open("stdout"), open("stderr")
				out, diagnostic := "handled\nfinished\n", "engine warning\n"
				if op == "probe" {
					out, diagnostic = "", ""
				} else if op == "rollback-remove" {
					out = "finished\n"
				}
				err := cmd.Run()
				stdout, _ := os.ReadFile(dir + "/stdout")
				stderr, _ := os.ReadFile(dir + "/stderr")
				if err != nil || string(stdout) != out || string(stderr) != diagnostic {
					t.Fatalf("%v stdout %q stderr %q", err, stdout, stderr)
				}
			})
		}
	}
}
