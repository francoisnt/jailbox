package resources

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/cmd/jailcore/internal/diagnostic"
	"github.com/francoisnt/jailbox/cmd/jailcore/internal/podman"
	"github.com/francoisnt/jailbox/internal/readiness"
	"github.com/francoisnt/jailbox/internal/sandbox"
	"golang.org/x/sys/unix"
)

type imageInfo struct {
	ID, Architecture string
	Config           struct{ Env []string }
}

const spaceAdvice = "Free space on the affected filesystem, then launch again."

// outOfSpace reports whether a write here or Podman's own output named a full disk.
func outOfSpace(err error) bool {
	var exit *exec.ExitError
	return errors.Is(err, unix.ENOSPC) ||
		errors.As(err, &exit) && bytes.Contains(bytes.ToLower(exit.Stderr), []byte("no space left on device"))
}

func imageFailure(message string, err error) error {
	failure := fmt.Errorf("%s: %w", message, err)
	switch {
	case errors.Is(err, unix.ENOSPC):
		return fmt.Errorf("%w. %s", failure, spaceAdvice)
	case outOfSpace(err):
		return fmt.Errorf("%w: no space left on device. %s", failure, spaceAdvice)
	}
	return failure
}

// Podman draws progress on the terminal during pulls and builds. Capturing that
// output would hide it, so point to the message Podman already printed.
func progressFailure(message string, err error) error {
	if err == nil {
		return nil
	}
	failure := imageFailure(message, err)
	if !outOfSpace(err) && errors.As(err, new(*exec.ExitError)) {
		return fmt.Errorf("%w. If Podman reported no space left on device, free space on that filesystem, then launch again.", failure)
	}
	return failure
}

func (o operations) inspectImage(ctx context.Context, name string) (imageInfo, error) {
	data, err := o.engine.Output(ctx, "image", "inspect", name)
	if err != nil {
		podman.WriteDiagnostics(o.diagnostic, err)
		return imageInfo{}, err
	}
	var rows []imageInfo
	if json.Unmarshal(data, &rows) != nil || len(rows) != 1 || !containerID.MatchString(strings.TrimPrefix(rows[0].ID, "sha256:")) {
		return imageInfo{}, fmt.Errorf("invalid image identity for '%s'", name)
	}
	return rows[0], nil
}

func (o operations) probe(ctx context.Context, args ...string) ([]byte, error) {
	// Even a probe creates a container. Let Podman finish --rm on interrupt.
	out := readiness.Buffer{Limit: readiness.OutputLimit}
	diagnostic := readiness.Buffer{Limit: readiness.OutputLimit}
	options := append([]string{"run", "--rm", "--network=none", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--http-proxy=false", "--env=BASH_ENV=", "--env=ENV="}, developmentOptions()...)
	args = append(options, args...)
	err := o.engine.Stream(ctx, &out, &diagnostic, args...)
	if out.Extra || diagnostic.Extra {
		// An oversized reply must not trigger the missing-shell fallback,
		// even if the process also returned 126 or 127.
		if err != nil {
			_, _ = o.diagnostic.Write(diagnostic.Bytes())
			return nil, fmt.Errorf("image probe output exceeded the limit (%v)", err)
		}
		return nil, errors.New("image probe output exceeded the limit")
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		exit.Stderr = diagnostic.Bytes()
	}
	return out.Bytes(), err
}

func probeExit(err error, codes ...int) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && slices.Contains(codes, exit.ExitCode())
}

func (o operations) ValidateImage(ctx context.Context, image, stage string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	problem := "no usable shell (tried /bin/sh and bash)"
	for _, shell := range []string{"/bin/sh", "bash"} {
		data, err := o.probe(ctx, "--entrypoint", shell, image, "-c", `for pm in apt-get apk dnf yum; do command -v "$pm" >/dev/null 2>&1 && echo "$pm" && exit 0; done; exit 1`)
		// Only an unavailable entrypoint warrants trying another shell.
		if probeExit(err, 126, 127) {
			continue
		}
		// The probe itself returns 1 when none of the managers exists.
		if err != nil && !probeExit(err, 1) {
			podman.WriteDiagnostics(o.diagnostic, err)
			return "", imageFailure(fmt.Sprintf("could not check development image %q", image), err)
		}
		if err == nil {
			switch name := strings.TrimSpace(string(data)); name {
			case "apt-get", "apk", "dnf", "yum":
				return name, nil
			}
			return "", errors.New("unexpected package manager probe output. Check the development image for shell startup output")
		}
		problem = "no supported package manager (apt-get, apk, dnf, yum) on PATH"
		break
	}
	if stage != "" {
		stage = "\nStage: " + stage
	}
	return "", fmt.Errorf("dev image has %s.\nDev image: %s\nThis looks like a production or distroless image.%s\nFix: use DEV_TARGET_STAGE to target a dev stage, or set DEV_IMAGE.", problem, image, stage)
}

func managedID(id string) bool {
	uid, err := strconv.Atoi(id)
	return err == nil && uid > 0 && uid <= sandbox.MaxManagedID && strconv.Itoa(uid) == id
}

func (o operations) ManagedID(ctx context.Context, image string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	data, err := o.probe(ctx, "--read-only", "--entrypoint", "/bin/sh", image, "-c", "set -e; id -u jailbox; id -g jailbox")
	if err != nil {
		podman.WriteDiagnostics(o.diagnostic, err)
		return "", imageFailure("could not resolve managed image identity", err)
	}
	uid, _, _ := strings.Cut(string(data), "\n")
	if !managedID(uid) || string(data) != uid+"\n"+uid+"\n" {
		return "", errors.New("invalid managed image identity")
	}
	return uid, nil
}

//go:embed _assets/Containerfile.wrapper _assets/Containerfile _assets/linux-amd64 _assets/linux-arm64
var imageFiles embed.FS

//go:embed _assets/tinyproxy.conf
var proxyConfig string

func (o operations) wrapper(ctx context.Context, image imageInfo, release, tag, uid string) error {
	arch := image.Architecture
	if arch != "amd64" && arch != "arm64" {
		return fmt.Errorf("unsupported development image architecture: %s (expected amd64 or arm64).", arch)
	}
	return buildHelperImage(arch, "wrapper", "Containerfile.wrapper", func(stage string) error {
		// Capture declared values from the same immutable ID as FROM. A RUN
		// environment also contains builder inputs and host proxy settings.
		data, err := json.Marshal(image.Config.Env)
		if err != nil {
			return err
		}
		if err := os.WriteFile(stage+"/image-env.json", data, 0600); err != nil {
			return err
		}
		// The base image is already local, so this build draws no pull progress.
		var output diagnostic.Tail
		err = o.engine.Stream(ctx, o.out, io.MultiWriter(o.diagnostic, &output), "build", "-t", tag, "-f", stage+"/Containerfile.wrapper", "--pull=never", "--arch", arch,
			"--build-arg", "DEV_IMAGE="+image.ID, "--build-arg", "USER_ID="+uid,
			"--build-arg", "JAILBOX_VERSION="+release, stage)
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			exit.Stderr = output
		}
		return err
	})
}

type ProxyBuild struct{ Tag, Release string }

func (o operations) ProxyImage(ctx context.Context, p ProxyBuild) error {
	tag, release := p.Tag, p.Release
	if err := ctx.Err(); err != nil {
		return err
	}
	// The proxy uses the engine's native Alpine image, even when the
	// development image runs under emulation or the engine is remote.
	data, err := o.engine.Output(ctx, "info", "--format", "{{.Host.Arch}}")
	if err != nil {
		podman.WriteDiagnostics(o.diagnostic, err)
		return fmt.Errorf("could not determine proxy image architecture: %w", err)
	}
	arch := strings.TrimSpace(string(data))
	if arch != "amd64" && arch != "arm64" {
		return fmt.Errorf("unsupported proxy image architecture: %s (expected amd64 or arm64).", arch)
	}
	return progressFailure("could not build the proxy image", buildHelperImage(arch, "tinyproxy", "Containerfile", func(stage string) error {
		if err := os.WriteFile(stage+"/tinyproxy.conf", []byte(proxyConfig), 0644); err != nil {
			return err
		}
		return o.engine.Stream(ctx, o.out, o.diagnostic, "build", "-t", tag, "-f", stage+"/Containerfile", "--build-arg", "JAILBOX_VERSION="+release, stage)
	}))
}

func buildHelperImage(arch, role, file string, build func(string) error) (result error) {
	stage, err := os.MkdirTemp("", "jailbox-"+role+".")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(stage)) }()
	for _, input := range []struct{ source, dest string }{{file, file}, {"linux-" + arch, "jailbox-container"}} {
		data, err := imageFiles.ReadFile("_assets/" + input.source)
		if err != nil {
			return err
		}
		if err := os.WriteFile(stage+"/"+input.dest, data, 0644); err != nil {
			return err
		}
	}
	if err := os.Chmod(stage+"/jailbox-container", 0755); err != nil {
		return err
	}
	return build(stage)
}

type Wrapper struct {
	Image, Tag, UID, Stage, Manager string
	External                        bool
}

func (o operations) Prepare(ctx context.Context, release string, w Wrapper) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, tag, uid, stage, manager := w.Image, w.Tag, w.UID, w.Stage, w.Manager
	exists, err := podman.Exists(ctx, o.engine, "image", name)
	if err != nil {
		podman.WriteDiagnostics(o.diagnostic, err)
		return fmt.Errorf("could not inspect development image '%s': %w", name, err)
	}
	if !exists {
		if !w.External {
			return fmt.Errorf("just-built development image '%s' is missing", name)
		}
		if err := o.engine.Stream(ctx, o.out, o.diagnostic, "pull", name); err != nil {
			return progressFailure(fmt.Sprintf("could not pull development image %q", name), err)
		}
	}
	// A moving tag must not cause a cached FROM to select an earlier image.
	base, err := o.inspectImage(ctx, name)
	if err != nil {
		return err
	}
	fmt.Fprintln(o.out, "📦 Building jailbox image...")
	if err := o.wrapper(ctx, base, release, tag, uid); err != nil {
		if outOfSpace(err) {
			return imageFailure("jailbox image build failed", err)
		}
		if stage != "" {
			stage = "\n  Stage:           " + stage
		}
		return fmt.Errorf("jailbox image build failed. %w\n  Dev image:       %s%s\n  Package manager: %s\n\nCommon causes:\n  - The selected stage is a production or distroless stage\n  - The wrapper prerequisites cannot be installed in this image\nFix: check the selected development target stage (DEV_TARGET_STAGE) or use a supported development image.", err, name, stage, manager)
	}
	return nil
}

func (o operations) ImageTag(ctx context.Context, name string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	found, err := podman.Exists(ctx, o.engine, "image", name)
	if err != nil {
		podman.WriteDiagnostics(o.diagnostic, err)
		return "", err
	}
	if !found {
		return "", nil
	}
	info, err := o.inspectImage(ctx, name)
	return info.ID, err
}

type Build struct{ Project, Tag, Path, Stage, Context string }

func (o operations) BuildImage(ctx context.Context, b Build) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	display, err := filepath.Rel(b.Project, b.Path)
	if err != nil {
		return err
	}
	fmt.Fprintf(o.out, "🏗️  Building dev image from %s...\n", display)
	args := []string{"build", "-t", b.Tag, "-f", b.Path}
	if b.Stage != "" {
		args = append(args, "--target", b.Stage)
	}
	return progressFailure("could not build the development image", o.engine.Stream(ctx, o.out, o.diagnostic, append(args, b.Context)...))
}
