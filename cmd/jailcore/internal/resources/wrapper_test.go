//go:build jailbox_integration

package resources

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/configuration"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/pathpolicy"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
)

// testing normally exits successfully if a renamed check no longer matches.
var wrapperSelected bool

func TestMain(m *testing.M) {
	code := m.Run()
	if code == 0 && !wrapperSelected {
		fmt.Fprintln(os.Stderr, "no wrapper check selected")
		code = 1
	}
	os.Exit(code)
}

// The stage worker owns cleanup and selects the same tests with a recording
// engine in portable. Never start Podman in ordinary Go unit tests.
func wrapperInputs(t *testing.T, count int) (operations, []string) {
	t.Helper()
	args := flag.Args()
	if len(args) != count {
		t.Fatal("missing wrapper fixture inputs")
	}
	wrapperSelected = true
	return New(podman.CLI{}, (*exec.Cmd).Run, os.Stdout), args
}

func TestWrapperStageBuild(t *testing.T) {
	o, a := wrapperInputs(t, 2)
	id, tag := a[0], a[1]
	image, err := o.inspectImage(t.Context(), id)
	if err != nil || image.ID != id {
		t.Fatalf("wrapper base changed: %v %v", image, err)
	}
	if err = o.wrapper(t.Context(), image, "dev", tag, strconv.Itoa(os.Getuid())); err != nil {
		t.Fatal(err)
	}
}

func TestWrapperSecurity(t *testing.T) {
	o, a := wrapperInputs(t, 6)
	image, dir, port, project, clone, commit := a[0], a[1], a[2], a[3], a[4], a[5]
	if image == "jailbox-test-uid-owned-by-other-user" {
		if _, err := o.ValidateImage(t.Context(), image, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, check := range []struct{ cmd, want string }{
		{"ls /sys/class/net", "lo"},
		{"grep ^CapEff: /proc/self/status", "CapEff: 0000000000000000"},
	} {
		data, err := o.probe(t.Context(), "--entrypoint", "/bin/sh", image, "-c", check.cmd)
		if err != nil || strings.Join(strings.Fields(string(data)), " ") != check.want {
			t.Fatalf("%s: %q %v", check.cmd, data, err)
		}
	}
	s := Credentials{dir, "jailbox-test", port, "jailbox", ""}
	if err := o.CreateSSH(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	p, err := (configuration.Config{}).Resolve(project, "bind", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := pathpolicy.PublishFile(p, os.Stderr, pathpolicy.Launch{Directory: s.root() + "/rules", Mode: "hold", Commit: commit, Digest: strings.Repeat("0", 64), Project: project, Source: clone}); err != nil {
		t.Fatal(err)
	}
}

func TestWrapperProxy(t *testing.T) {
	o, _ := wrapperInputs(t, 0)
	if err := o.ProxyImage(t.Context(), ProxyBuild{Release: "dev", Tag: "jailbox-wrapper-proxy"}); err != nil {
		t.Fatal(err)
	}
}
