//go:build jailbox_integration

package resources

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/francoisnt/jailbox/host/core/internal/compatibility"
	"github.com/francoisnt/jailbox/host/core/internal/configuration"
	"github.com/francoisnt/jailbox/host/core/internal/pathpolicy"
	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/host/core/internal/podmantest"
	"github.com/francoisnt/jailbox/host/core/internal/readiness"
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
	p, err := (configuration.Config{}).Resolve(project, "bind", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := pathpolicy.PublishFile(p, os.Stderr, pathpolicy.Launch{Directory: s.root() + "/rules", Mode: "off", Digest: strings.Repeat("0", 64), Project: project, Source: project}); err != nil {
		t.Fatal(err)
	}
}

func checkMountSession(t *testing.T, o operations, config, project, remote string, p configuration.Policy, want error) {
	t.Helper()
	err := o.Session(t.Context(), readiness.Target{Config: config, Host: "jailbox-test", Release: "dev"}, Session{Mode: "mounts", Remote: remote, Source: project, Project: project, Writable: p.Writable, Write: p.Write, Hidden: p.Hidden, ReadOnly: p.ReadOnly})
	if err != want {
		t.Fatalf("mount validation: %v want %v", err, want)
	}
}

func TestWrapperDecoys(t *testing.T) {
	o, a := wrapperInputs(t, 2)
	config, project := a[0], a[1]
	const remote = "/home/jailbox/project"
	directory := project + "/.github/workflows"
	original, err := os.Lstat(directory)
	if err != nil || !original.IsDir() {
		t.Fatal("missing directory decoy")
	}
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
	checkMountSession(t, o, config, project, remote, p, nil)
	p.ReadOnly = append(p.ReadOnly, "Dockerfile", ".github/workflows")
	checkMountSession(t, o, config, project, remote, p, compatibility.Refusal("read-only mount '"+remote+"/Dockerfile' could not be established"))
	p.ReadOnly = []string{".github/workflows"}
	checkMountSession(t, o, config, project, remote, p, compatibility.Refusal("read-only mount '"+remote+"/.github/workflows' could not be established"))
	entries, err := os.ReadDir(directory)
	dir, statErr := os.Lstat(directory)
	if err != nil || statErr != nil || len(entries) != 0 || !os.SameFile(original, dir) || original.Mode() != dir.Mode() || original.ModTime() != dir.ModTime() {
		t.Fatal("validation changed directory decoy")
	}
	after, err := os.ReadFile(file)
	current, statErr := os.Lstat(file)
	if err != nil || statErr != nil || !os.SameFile(info, current) || current.Mode() != info.Mode() || current.ModTime() != info.ModTime() || !bytes.Equal(before, after) {
		t.Fatal("validation changed the decoy")
	}
}

func TestWrapperLanes(t *testing.T) {
	o, a := wrapperInputs(t, 5)
	project, name, uid, shape, parent := a[0], a[1], a[2], a[3], a[4]
	file, hidden := "lane/Containerfile", "lane/Containerfile"
	ro, rw := []string{"lane/hidden/child"}, []string{"lane"}
	switch shape {
	case "alternating":
		file = "lane/protected/generated/Containerfile"
		hidden = "lane/protected/generated/restricted/output/hidden"
		ro = []string{"lane/protected/generated/restricted", "lane/protected", "lane/protected", "lane/policy", ".git/config", ".git/hooks"}
		rw = []string{"lane/protected/generated/restricted/output", "lane/protected/generated", "lane", file, hidden, "single", ".git"}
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
		if err = o.BuildImage(t.Context(), Build{Project: project, Tag: image, Path: b.Path, Context: b.Context}); err != nil {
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
	checkMountSession(t, o, "", project, "/project", p, nil)
}

func TestWrapperProxy(t *testing.T) {
	o, args := wrapperInputs(t, 1)
	if err := o.ProxyImage(t.Context(), ProxyBuild{Release: "dev", Tag: "jailbox-wrapper-proxy", Root: args[0]}); err != nil {
		t.Fatal(err)
	}
}

// Exercise both layouts with the actual installed binaries. Cross the two
// architectures to catch accidentally selecting the wrapper for the sidecar.
func TestWrapperPrograms(t *testing.T) {
	o, args := wrapperInputs(t, 2)
	root, version := args[0], args[1]
	for _, pair := range [][2]string{{"amd64", "arm64"}, {"arm64", "amd64"}} {
		builds := 0
		o.engine = podmantest.Engine{Run: func(command ...string) ([]byte, error) {
			if command[0] == "info" {
				return []byte(pair[1] + "\n"), nil
			}
			if command[0] != "build" || builds >= 2 {
				t.Fatal(command)
			}
			arch := pair[builds]
			builds++
			context := command[len(command)-1]
			want, err := os.ReadFile(root + "/libexec/linux-" + arch + "/jailbox-container")
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(context + "/jailbox-container")
			if err != nil || !bytes.Equal(got, want) || !slices.Contains(command, "JAILBOX_VERSION="+version) {
				t.Fatal(command, err)
			}
			i := slices.Index(command, "--arch")
			if builds == 1 {
				if i < 0 || i+1 >= len(command) || command[i+1] != arch {
					t.Fatal("wrong wrapper architecture", command)
				}
			} else if i >= 0 {
				t.Fatal("proxy build overrides native architecture", command)
			}
			return nil, nil
		}}
		cache, err := cacheKey(root + "/container")
		if err != nil {
			t.Fatal(err)
		}
		if err := o.wrapper(t.Context(), imageInfo{ID: "base", Architecture: pair[0]}, version, root, "wrapper", "1000", cache, root+"/container"); err != nil {
			t.Fatal(err)
		}
		if err := o.ProxyImage(t.Context(), ProxyBuild{Release: version, Tag: "proxy", Root: root}); err != nil {
			t.Fatal(err)
		}
		if builds != 2 {
			t.Fatal(builds)
		}
	}
}
