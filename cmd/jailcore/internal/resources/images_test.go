package resources

import (
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podmantest"
)

func TestImageInspection(t *testing.T) {
	id := strings.Repeat("d", 64)
	row := `[{"Id":"` + id + `","Architecture":"arm64"}]`
	failed := errors.New("image inspection failed")
	for _, tc := range []struct {
		reply string
		err   error
		ok    bool
	}{
		{row, nil, true}, {row, failed, false}, {"", nil, false}, {"[]", nil, false}, {`[{"Id":"partial"}]`, nil, false}, {`[{},{}]`, nil, false},
	} {
		o := operations{diagnostic: io.Discard, engine: podmantest.Engine{Run: func(...string) ([]byte, error) { return []byte(tc.reply), tc.err }}}
		image, err := o.inspectImage(t.Context(), "image")
		if (err == nil) != tc.ok || tc.ok && (image.ID != id || image.Architecture != "arm64") {
			t.Errorf("image %v, %v", image, err)
		}
	}
}

func TestManagedUser(t *testing.T) {
	for _, reply := range []string{"1002\n1002\n", "1002\n1002", "1002\n1002\n\n", "", "0\n0\n", "01002\n01002\n", "1002\n1003\n", "60001\n60001\n", "1002\n1002\nnoise"} {
		for _, status := range []error{nil, errors.New("probe failed")} {
			o := operations{diagnostic: io.Discard, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
				if !slices.Equal(args[:16], []string{"run", "--rm", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--http-proxy=false", "--env=BASH_ENV=", "--env=ENV=", "--workdir=/", "--image-volume=ignore", "--no-healthcheck", "--stop-signal=SIGTERM", "--read-only", "--entrypoint", "/bin/sh", "wrapper"}) {
					t.Fatal(args)
				}
				return []byte(reply), status
			}}}
			id, err := o.ManagedID(t.Context(), "wrapper")
			if (err == nil) != (reply == "1002\n1002\n" && status == nil) || err == nil && id != "1002" {
				t.Errorf("managed user from %q (%v) returned %q, %v", reply, status, id, err)
			}
		}
	}
}

func writeFixture(t *testing.T, file, data string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, mode); err != nil {
		t.Fatal(err)
	}
}

func TestWrapperBuild(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("TMPDIR", dir)
	// A real copy into a private build context must select the image's
	// architecture and remove the staged helper even when the build fails.
	writeFixture(t, dir+"/podman", `#!/bin/sh
case "$*" in
    "image exists base") exit 0 ;;
    "image inspect base") echo "$IMAGE_INFO"; exit 0 ;;
esac
for last do :; done
test -x "$last/jailbox-container" || exit 1
cat "$last/Containerfile.wrapper"
cat "$last/image-env.json"
echo
printf '%s\n' "$@"
exit 42
`, 0700)
	for _, arch := range []string{"amd64", "arm64", "386"} {
		var out strings.Builder
		id := strings.Repeat("f", 64)
		t.Setenv("IMAGE_INFO", fmt.Sprintf(`[{"Id":"%s","Architecture":"%s","Config":{"Env":["TOOL=parent","TOOL=child"]}}]`, id, arch))
		o := operations{out: &out, diagnostic: io.Discard, engine: podman.CLI{}, execute: (*exec.Cmd).Run}
		err := o.Prepare(t.Context(), "dev", Wrapper{Image: "base", Tag: "wrapper", UID: "1000", Stage: "dev", Manager: "apk"})
		if err == nil || !strings.Contains(err.Error(), "Stage:           dev") || !strings.Contains(err.Error(), "Fix:") || strings.Contains(out.String(), "Fix:") {
			t.Fatalf("diagnostic %v stdout %q", err, out.String())
		}
		if arch == "386" {
			if !strings.Contains(err.Error(), "unsupported development image architecture: 386") || strings.Contains(out.String(), "helper") {
				t.Fatal(err)
			}
			continue
		}
		for _, part := range []string{"COPY image-env.json jailbox-container", `["TOOL=parent","TOOL=child"]`, "--arch\n" + arch + "\n", "DEV_IMAGE=" + id + "\n", "JAILBOX_VERSION=dev\n", "USER_ID=1000\n"} {
			if !strings.Contains(out.String(), part) {
				t.Fatalf("missing %q in %q", part, out.String())
			}
		}
		// Extra build arguments can invalidate setup across checkout and installed layouts.
		if strings.Count(out.String(), "\n--build-arg\n") != 3 {
			t.Fatalf("unexpected wrapper build arguments in %q", out.String())
		}
		files, err := filepath.Glob(dir + "/jailbox-wrapper.*")
		if err != nil || len(files) > 0 {
			t.Fatalf("staging files %q, %v", files, err)
		}
	}
}

func TestValidateImage(t *testing.T) {
	missing := exec.Command("sh", "-c", "exit 127").Run()
	unavailable := exec.Command("sh", "-c", "exit 126").Run()
	noManager := exec.Command("false").Run()
	for _, tc := range []struct {
		probes        []error
		want, problem string
	}{
		{[]error{nil}, "apk", ""},
		{[]error{missing, nil}, "apk", ""},
		{[]error{missing, unavailable}, "", "no usable shell"},
		{[]error{noManager}, "", "no supported package manager"},
	} {
		calls := 0
		o := operations{diagnostic: io.Discard, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
			if calls >= len(tc.probes) {
				t.Fatal("unexpected probe", args)
			}
			shell := "/bin/sh"
			if calls > 0 {
				shell = "bash"
			}
			if !slices.Equal(args[:15], []string{"run", "--rm", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--http-proxy=false", "--env=BASH_ENV=", "--env=ENV=", "--workdir=/", "--image-volume=ignore", "--no-healthcheck", "--stop-signal=SIGTERM", "--entrypoint", shell, "dev"}) {
				t.Fatal(args)
			}
			calls++
			return []byte("apk\n"), tc.probes[calls-1]
		}}}
		got, err := o.ValidateImage(t.Context(), "dev", "builder")
		if got != tc.want || calls != len(tc.probes) || (err == nil) != (tc.problem == "") ||
			err != nil && (!strings.Contains(err.Error(), tc.problem) || !strings.Contains(err.Error(), "Stage: builder")) {
			t.Fatalf("probes %v returned %q, %v after %d calls", tc.probes, got, err, calls)
		}
	}
}

type noisyProbe struct {
	podmantest.Engine
	stdout, stderr string
	err            error
}

func (p noisyProbe) Stream(_ context.Context, out, diagnostic io.Writer, _ ...string) error {
	for writer, data := range map[io.Writer]string{out: p.stdout, diagnostic: p.stderr} {
		if n, err := io.WriteString(writer, data); err != nil || n != len(data) {
			return errors.New("short probe write")
		}
	}
	return p.err
}

func TestUnexpectedProbeOutput(t *testing.T) {
	o := operations{engine: noisyProbe{stdout: "Welcome!\napk\n"}, diagnostic: io.Discard}
	manager, err := o.ValidateImage(t.Context(), "dev", "")
	if manager != "" || err == nil || !strings.Contains(err.Error(), "unexpected package manager probe output") {
		t.Fatalf("unexpected startup output returned %q, %v", manager, err)
	}
}

func TestProbeOutputLimit(t *testing.T) {
	padding := strings.Repeat(" ", 1<<20)
	failed := exec.Command("sh", "-c", "exit 126").Run()
	for _, probe := range []noisyProbe{
		{stdout: "apk" + padding},
		{stdout: "apk", stderr: padding},
		{stderr: "cannot start shell" + padding, err: failed},
	} {
		var diagnostics strings.Builder
		o := operations{engine: probe, diagnostic: &diagnostics}
		if got, err := o.ValidateImage(t.Context(), "dev", ""); got != "" || err == nil || !strings.Contains(err.Error(), "exceeded") || !strings.Contains(err.Error(), "could not check development image") {
			t.Fatalf("oversized probe: %q, %v", got, err)
		}
		if probe.err != nil && (!strings.HasPrefix(diagnostics.String(), "cannot start shell") || diagnostics.Len() > 16<<10) {
			t.Fatalf("lost or unbounded diagnostic (%d bytes)", diagnostics.Len())
		}
	}
}

func TestImageEngineFailure(t *testing.T) {
	killed := exec.Command("sh", "-c", "kill -TERM $$").Run()
	o := operations{diagnostic: io.Discard, engine: noisyProbe{err: killed}}
	if _, err := o.ValidateImage(t.Context(), "base", ""); err == nil || !strings.Contains(err.Error(), "could not check development image") {
		t.Fatal(err)
	}

	_, failure := exec.Command("sh", "-c", "echo registry unreachable >&2; exit 125").Output()
	for _, tc := range []struct {
		operation string
		run       func(operations) error
		failAt    int
	}{
		{"image-validate", func(o operations) error { _, err := o.ValidateImage(t.Context(), "base", ""); return err }, 1},
		{"image-validate", func(o operations) error { _, err := o.ValidateImage(t.Context(), "base", ""); return err }, 2},
		{"image-user", func(o operations) error { _, err := o.ManagedID(t.Context(), "base"); return err }, 1},
		{"image-prepare", func(o operations) error {
			return o.Prepare(t.Context(), "dev", Wrapper{Image: "base", Tag: "tag", UID: "1000", External: true, Manager: "apk"})
		}, 1},
	} {
		var diagnostics strings.Builder
		calls := 0
		o := operations{diagnostic: &diagnostics, out: io.Discard, engine: podmantest.Engine{Run: func(...string) ([]byte, error) {
			calls++
			if calls < tc.failAt {
				return nil, exec.Command("sh", "-c", "exit 126").Run()
			}
			return []byte("apk\n"), failure
		}}}
		err := tc.run(o)
		if !errors.Is(err, failure) || calls != tc.failAt || diagnostics.String() != "registry unreachable\n" || strings.Contains(err.Error(), "distroless") {
			t.Fatalf("%s failed after %d calls: %v, %q", tc.operation, calls, err, diagnostics.String())
		}
	}
}

func TestImageSpaceAdvice(t *testing.T) {
	fail := func(script string) error {
		_, err := exec.Command("sh", "-c", script).Output()
		return err
	}
	full := fail("echo 'Error: write /storage/layers.json: no space left on device' >&2; exit 125")
	other := fail("echo registry unreachable >&2; exit 125")
	info := []byte(`[{"Id":"` + strings.Repeat("f", 64) + `","Architecture":"amd64"}]`)
	for _, op := range []struct {
		name, failAt string
		run          func(operations) error
	}{
		{"validate", "run", func(o operations) error { _, err := o.ValidateImage(t.Context(), "base", ""); return err }},
		{"user", "run", func(o operations) error { _, err := o.ManagedID(t.Context(), "base"); return err }},
		{"wrapper", "build", func(o operations) error {
			return o.Prepare(t.Context(), "dev", Wrapper{Image: "base", Tag: "tag", UID: "1000", Manager: "apk"})
		}},
	} {
		for _, cause := range []error{full, other} {
			var output strings.Builder
			o := operations{out: io.Discard, diagnostic: &output, engine: podmantest.Engine{Run: func(args ...string) ([]byte, error) {
				if args[0] == op.failAt {
					return nil, cause
				}
				return info, nil
			}}}
			err := op.run(o)
			if !errors.Is(err, cause) || strings.Contains(err.Error(), spaceAdvice) != (cause == full) {
				t.Errorf("%s: unexpected advice: %v", op.name, err)
			}
			if cause == full && (strings.Contains(err.Error(), "DEV_TARGET_STAGE") || !strings.Contains(output.String(), "layers.json")) {
				t.Errorf("%s: misleading or hidden failure: %v, %q", op.name, err, output.String())
			}
		}
	}

	// Terminal progress is not captured, so this advice must stay conditional.
	o := operations{out: io.Discard, diagnostic: io.Discard, engine: noisyProbe{err: exec.Command("false").Run()}}
	err := o.BuildImage(t.Context(), Build{Project: "/p", Path: "/p/Containerfile", Tag: "dev", Context: "/p"})
	if err == nil || !strings.Contains(err.Error(), "If Podman reported no space left on device") {
		t.Errorf("unexpected build failure: %v", err)
	}
	if err := progressFailure("build", context.Canceled); !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "space") {
		t.Errorf("cancellation blamed on storage: %v", err)
	}
	if err := imageFailure("build", &os.PathError{Op: "write", Path: "helper", Err: syscall.ENOSPC}); !strings.Contains(err.Error(), spaceAdvice) {
		t.Errorf("lost advice for a staging failure: %v", err)
	}
}

func TestProxyImage(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64", "386", ""} {
		built := ""
		engine := podmantest.Engine{Run: func(args ...string) ([]byte, error) {
			if slices.Equal(args, []string{"info", "--format", "{{.Host.Arch}}"}) {
				return []byte(arch + "\n"), nil
			}
			built = args[len(args)-1]
			if !slices.Equal(args, []string{"build", "-t", "proxy", "-f", built + "/Containerfile", "--build-arg", "JAILBOX_VERSION=1.2.3", built}) {
				t.Fatal(args)
			}
			checkProgram(t, built, arch)
			for path, want := range map[string]string{"Containerfile": "FROM alpine:", "tinyproxy.conf": "FilterDefaultDeny Yes"} {
				data, err := os.ReadFile(built + "/" + path)
				if err != nil || !strings.Contains(string(data), want) {
					t.Fatal(path, err)
				}
			}
			return nil, nil
		}}
		o := New(engine, (*exec.Cmd).Run, io.Discard)
		err := o.ProxyImage(t.Context(), ProxyBuild{Release: "1.2.3", Tag: "proxy"})
		valid := arch == "amd64" || arch == "arm64"
		if (err == nil) != valid || (built != "") != valid {
			t.Fatal(arch, err)
		}
		if _, err := os.Stat(built); !os.IsNotExist(err) {
			t.Fatal("leaked context", built)
		}
	}
}

func checkProgram(t *testing.T, stage, arch string) {
	t.Helper()
	path := stage + "/jailbox-container"
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, err)
	}
	binary, err := elf.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer binary.Close()
	if binary.Machine != map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[arch] {
		t.Fatalf("wanted %s, got %s", arch, binary.Machine)
	}
}

// Cross the architectures to catch selecting the wrapper helper for the sidecar.
func TestWrapperPrograms(t *testing.T) {
	o := New(nil, (*exec.Cmd).Run, io.Discard)
	version := "dev"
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
			checkProgram(t, context, arch)
			if !slices.Contains(command, "JAILBOX_VERSION="+version) {
				t.Fatal(command)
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
		if err := o.wrapper(t.Context(), imageInfo{ID: "base", Architecture: pair[0]}, version, "wrapper", "1000"); err != nil {
			t.Fatal(err)
		}
		if err := o.ProxyImage(t.Context(), ProxyBuild{Release: version, Tag: "proxy"}); err != nil {
			t.Fatal(err)
		}
		if builds != 2 {
			t.Fatal(builds)
		}
	}
}
