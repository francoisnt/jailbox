//go:build jailbox_integration

package resources

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/host/core/internal/configuration"
	"github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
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
	o, a := wrapperInputs(t, 4)
	root, id, tag, sources := a[0], a[1], a[2], a[3]
	cache, err := cacheKey(root + "/container")
	if err != nil {
		t.Fatal(err)
	}
	image, err := o.inspectImage(t.Context(), id)
	if err != nil || image.ID != id {
		t.Fatalf("wrapper base changed: %v %v", image, err)
	}
	if err = o.wrapper(t.Context(), image, "dev", root, tag, strconv.Itoa(os.Getuid()), cache, sources); err != nil {
		t.Fatal(err)
	}
}

func TestWrapperSecurity(t *testing.T) {
	o, a := wrapperInputs(t, 4)
	image, dir, port, project := a[0], a[1], a[2], a[3]
	if image == "jailbox-test-uid-owned-by-other-user" {
		if _, err := o.validateImage(t.Context(), image, ""); err != nil {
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
	s := credentials{dir, "jailbox-test", port, "jailbox", ""}
	if err := o.create(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	if err := pathpolicy.PublishFile(strings.NewReader("root\ttrue\n"), os.Stderr, s.root()+"/rules", "off", strings.Repeat("0", 64), "", project, project); err != nil {
		t.Fatal(err)
	}
}

func checkMountSession(t *testing.T, o operations, root, config, project, remote string, p configuration.Policy, want string) {
	t.Helper()
	args := []string{config, "jailbox-test", root + "/container/checks/validate-session.sh", "mounts", remote, "", strconv.FormatBool(p.Writable), project, project, "", ""}
	for _, paths := range [][]string{p.Write, p.Hidden, p.ReadOnly} {
		args = append(args, strconv.Itoa(len(paths)))
		args = append(args, paths...)
	}
	reply, err := o.Query(t.Context(), "dev", "session", args...)
	if err != nil || reply != want {
		t.Fatalf("mount validation: %q %v, want %q", reply, err, want)
	}
}

func TestWrapperDecoys(t *testing.T) {
	o, a := wrapperInputs(t, 3)
	root, config, project := a[0], a[1], a[2]
	const remote = "/home/jailbox/project"
	file := project + "/Dockerfile"
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("missing regular decoy")
	}
	before, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	p := configuration.Policy{Writable: true, ReadOnly: []string{"Containerfile", ".git/hooks"}}
	checkMountSession(t, o, root, config, project, remote, p, "ok")
	p.ReadOnly = append(p.ReadOnly, "Dockerfile", ".github/workflows")
	checkMountSession(t, o, root, config, project, remote, p, "refuse read-only mount '"+remote+"/Dockerfile' could not be established")
	after, err := os.ReadFile(file)
	current, statErr := os.Lstat(file)
	if err != nil || statErr != nil || !os.SameFile(info, current) || current.Mode() != info.Mode() || current.ModTime() != info.ModTime() || !bytes.Equal(before, after) {
		t.Fatal("validation changed the decoy")
	}
	p.ReadOnly = []string{".github/workflows"}
	checkMountSession(t, o, root, config, project, remote, p, "refuse read-only mount '"+remote+"/.github/workflows' could not be established")
}

func TestWrapperLanes(t *testing.T) {
	o, a := wrapperInputs(t, 6)
	root, project, name, uid, shape, parent := a[0], a[1], a[2], a[3], a[4], a[5]
	file, hidden := "lane/Containerfile", "lane/Containerfile"
	ro, rw := []string{"lane/hidden/child"}, []string{"lane"}
	switch shape {
	case "alternating":
		file = "lane/protected/generated/Containerfile"
		hidden = "lane/protected/generated/restricted/output/hidden"
		ro = []string{"lane/protected/generated/restricted", "lane/protected", "lane/protected"}
		rw = []string{"lane/protected/generated/restricted/output", "lane/protected/generated", "lane", file, hidden}
	case "ancestor":
		file, hidden = "lane/hidden/Containerfile", "lane/hidden"
	case "exact":
	default:
		t.Fatal(shape)
	}
	if parent == "readonly" {
		ro = append(ro, "lane")
		rw = nil
	}
	c, err := configuration.Load([]string{"JAILBOX_CONFIG_DEV_CONTAINERFILE=" + file})
	if err != nil {
		t.Fatal(err)
	}
	c.Arrays["WRITABLE_PATHS"], c.Arrays["READONLY_PATHS"], c.Arrays["HIDDEN_PATHS"] = rw, ro, []string{hidden, hidden}
	b, err := c.Build(project, "build")
	if err != nil {
		t.Fatal(err)
	}
	image := name + "-dev"
	if parent == "writable" {
		if err = o.Do(t.Context(), "dev", "image-build", project, image, b.Path, "", b.Context); err != nil {
			t.Fatal(err)
		}
	}
	p, err := c.Resolve(project, "initialize", b.Input, false)
	if err != nil {
		t.Fatal(err)
	}
	if p.Writable != (parent == "readonly") {
		t.Fatal("wrong base permissions")
	}
	mounts, mask, err := (Config{Source: project, Remote: "/project", Overlays: p.Overlays, Hidden: p.Hidden}).mounts()
	if err != nil || mask != "mask=/project/"+hidden {
		t.Fatal(mask, err)
	}
	args := []string{"run", "-d", "--name", name, "--network", "none", "--read-only"}
	if shape != "alternating" {
		args = append(args, "--tmpfs", "/tmp:rw,noexec,nosuid,nodev")
	}
	opts := "Z,ro,rprivate"
	if p.Writable {
		opts = "Z,rprivate"
	}
	args = append(args, "--userns=keep-id:uid="+uid+",gid="+uid, "--user", uid+":"+uid, "--cap-drop=ALL", "--security-opt=no-new-privileges", "--entrypoint", "sleep", "-v", project+":/project:"+opts)
	args = append(args, mounts...)
	args = append(args, "--security-opt", mask, image, "300")
	if err = o.engine.Stream(t.Context(), os.Stdout, os.Stderr, args...); err != nil {
		t.Fatal(err)
	}
	checkMountSession(t, o, root, "", project, "/project", p, "ok")
}
