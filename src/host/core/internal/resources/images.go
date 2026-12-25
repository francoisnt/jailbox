package resources

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/francoisnt/jailbox/host/core/internal/podman"
	"github.com/francoisnt/jailbox/internal/readiness"
	"github.com/francoisnt/jailbox/internal/sandbox"
)

type imageInfo struct {
	ID, Architecture string
	Config           struct{ Env []string }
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
		if _, err := o.probe(ctx, "--entrypoint", shell, image, "-c", "exit 0"); err != nil {
			// Podman reserves 126 and 127 for an unavailable entrypoint.
			if probeExit(err, 126, 127) {
				continue
			}
			podman.WriteDiagnostics(o.diagnostic, err)
			return "", fmt.Errorf("could not probe shell in image %q: %w", image, err)
		}
		data, err := o.probe(ctx, "--entrypoint", shell, image, "-c", `for pm in apt-get apk dnf yum; do command -v "$pm" >/dev/null 2>&1 && echo "$pm" && exit 0; done; exit 1`)
		// The probe itself returns 1 when none of the managers exists.
		if err != nil && !probeExit(err, 1) {
			podman.WriteDiagnostics(o.diagnostic, err)
			return "", fmt.Errorf("could not probe package manager in image %q: %w", image, err)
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
		return "", fmt.Errorf("could not resolve managed image identity: %w", err)
	}
	uid, _, _ := strings.Cut(string(data), "\n")
	if !managedID(uid) || string(data) != uid+"\n"+uid+"\n" {
		return "", errors.New("invalid managed image identity")
	}
	return uid, nil
}

// WalkDir provides deterministic order. The helper itself is a separate COPY
// layer, so Podman also invalidates setup when its compiled bytes change.
func cacheKey(root string) (string, error) {
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	err = fs.WalkDir(os.DirFS(root), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch name {
		case "cmd", "internal":
			return fs.SkipDir
		}
		if d.Type().IsRegular() {
			data, err := os.ReadFile(root + "/" + name)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%s\x00%x", name, sha256.Sum256(data))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func (o operations) wrapper(ctx context.Context, image imageInfo, release, root, tag, uid, cache, sources string) error {
	arch := image.Architecture
	if arch != "amd64" && arch != "arm64" {
		return fmt.Errorf("unsupported development image architecture: %s (expected amd64 or arm64).", arch)
	}
	return o.buildHelperImage(ctx, root, arch, "wrapper", []string{sources + "/Containerfile.wrapper", sources + "/runtime"}, func(stage string) error {
		// Capture declared values from the same immutable ID as FROM. A RUN
		// environment also contains builder inputs and host proxy settings.
		data, err := json.Marshal(image.Config.Env)
		if err != nil {
			return err
		}
		if err := os.WriteFile(stage+"/image-env.json", data, 0600); err != nil {
			return err
		}
		return o.engine.Stream(ctx, o.out, o.diagnostic, "build", "-t", tag, "-f", stage+"/Containerfile.wrapper", "--pull=never", "--arch", arch,
			"--build-arg", "DEV_IMAGE="+image.ID, "--build-arg", "USER_ID="+uid,
			"--build-arg", "JAILBOX_INSTALL_CACHE_BUST="+cache, "--build-arg", "JAILBOX_VERSION="+release, stage)
	})
}

type ProxyBuild struct{ Root, Tag, Release string }

func (o operations) ProxyImage(ctx context.Context, p ProxyBuild) error {
	root, tag, release := p.Root, p.Tag, p.Release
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
	file := root + "/libexec/images/Containerfile"
	if info, err := os.Stat(file); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("missing proxy Containerfile: %s. Build checkout programs with scripts/build-programs.sh or reinstall jailbox.", file)
	}
	return o.buildHelperImage(ctx, root, arch, "tinyproxy", []string{file, root + "/container/tinyproxy/tinyproxy.conf"}, func(stage string) error {
		return o.engine.Stream(ctx, o.out, o.diagnostic, "build", "-t", tag, "-f", stage+"/Containerfile", "--build-arg", "JAILBOX_VERSION="+release, stage)
	})
}

func (o operations) buildHelperImage(ctx context.Context, root, arch, role string, files []string, build func(string) error) (result error) {
	program := root + "/libexec/linux-" + arch + "/jailbox-container"
	if info, err := os.Stat(program); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return fmt.Errorf("jailbox helper is missing or not executable: %s. Build checkout programs with scripts/build-programs.sh or reinstall jailbox.", program)
	}
	stage, err := os.MkdirTemp("", "jailbox-"+role+".")
	if err != nil {
		return err
	}
	defer func() { result = errors.Join(result, os.RemoveAll(stage)) }()
	args := append([]string{"-Rp", "--"}, files...)
	if err := o.command(ctx, o.out, o.diagnostic, "cp", append(args, stage+"/")...); err != nil {
		return err
	}
	if err := o.command(ctx, o.out, o.diagnostic, "cp", "--", program, stage+"/jailbox-container"); err != nil {
		return err
	}
	if err := os.Chmod(stage+"/jailbox-container", 0755); err != nil {
		return err
	}
	return build(stage)
}

type Wrapper struct {
	Root, Image, Tag, UID, Stage, Manager string
	External                              bool
}

func (o operations) Prepare(ctx context.Context, release string, w Wrapper) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, name, tag, uid, stage, manager := w.Root, w.Image, w.Tag, w.UID, w.Stage, w.Manager
	cache, err := cacheKey(root + "/container")
	if err != nil {
		return err
	}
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
			return err
		}
	}
	// A moving tag must not cause a cached FROM to select an earlier image.
	base, err := o.inspectImage(ctx, name)
	if err != nil {
		return err
	}
	fmt.Fprintln(o.out, "📦 Building jailbox image...")
	if err := o.wrapper(ctx, base, release, root, tag, uid, cache, root+"/container"); err != nil {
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
	return o.engine.Stream(ctx, o.out, o.diagnostic, append(args, b.Context)...)
}
