# Designing a development image for jailbox

When a project has no Containerfile or Dockerfile, `jailbox init` writes a starter Containerfile with a fully qualified Debian image name. Jailbox selects that base image when it builds the programs. Updating jailbox leaves your existing Containerfile alone.

Share a toolchain between development and the application build. Keep application startup in the production stage. For a Go module with a main package at the root, try this Containerfile.

```dockerfile
FROM docker.io/library/golang:1.27-trixie AS dev
ENV GOPATH=/home/jailbox/go CGO_ENABLED=0

FROM dev AS build
WORKDIR /src
COPY . .
RUN go build -o /app .

FROM scratch AS production
COPY --from=build /app /app
ENTRYPOINT ["/app"]
```

Select the development stage in `jailbox.conf`.

```ini
DEV_TARGET_STAGE=dev
```

Podman can still build the final application normally. If you need extra build inputs, build the development stage separately, for example with a project-defined build argument.

```sh
podman build --target dev --build-arg FEATURES=debug -t localhost/project-dev .
```

Use `DEV_IMAGE=localhost/project-dev` in place of the stage selection. Jailbox uses a local image when available. Rebuild or pull it yourself to refresh a tag. Running and resumed containers keep their original image and environment. Run `jailbox stop` and launch again to pick up changes. Save work in temporary storage and check [home retention](development.md#reproducible-home-setup) first.

## Requirements

- Use a Linux amd64 or arm64 image that your Podman engine can run. Provide a working shell for probes and builds, preferably `/bin/sh`, and put the package manager and system utilities on `PATH`. Jailbox checks for a package manager through `/bin/sh` and tries Bash if Podman cannot start that shell. The wrapper also uses shell-form `RUN` instructions.
- Debian-family images need `apt-get`, Alpine needs `apk`, and Fedora or related images need `dnf` or `yum`. Root must be able to install packages from working repositories. The wrapper checks that the installed SSH server accepts `SetEnv`, introduced in OpenSSH 7.8. It installs OpenSSH, Bash at `/bin/bash`, Git, curl, certificates, tar, process tools and distribution-specific libraries. Even headless launches build this wrapper. Minimal and distroless final stages often lack these prerequisites.
- Allow account creation and leave the `jailbox` user and group names free. Jailbox preserves other users and chooses an unused numeric ID for both user and group. Podman maps the host user to this non-root account. Jailbox selects and verifies `/home/jailbox` as its home even when the image uses a different default for new accounts. Account creation must honor this path. Podman can populate a new empty volume from image files under `/home/jailbox`. A retained home keeps its contents across image changes and masks the new image’s files there. Keep tools accessible outside private homes.
- Jailbox starts SSH instead of your `ENTRYPOINT` and `CMD`. Probes and wrapper setup start at `/`. Image `WORKDIR`, automatic `VOLUME` mounts, health checks and stop signals do not control the sandbox. Jailbox uses SIGTERM, checks readiness itself and publishes only SSH on host loopback. Move required initialization into the development build or [home setup](development.md#reproducible-home-setup). An ignored volume gives no writable storage.
- Reserve `/portal` for [file exchange](development.md#exchange-files). The writable mount hides any directory and its contents there while the sandbox runs. The path can also be absent. A file or symbolic link there makes wrapper setup fail. Remove or relocate it in the development image.
- Install shared tools and system dependencies at build time. The root filesystem is read-only. Use the managed home for persistent downloads and preferences, writable project paths for build output and `/tmp` for disposable files. Keep the checkout outside jailbox state. Jailbox mounts the workspace at `/home/jailbox/project` and starts `shell`, `exec` and home setup there. A plain SSH login starts in the home.

Jailcore stages the embedded Linux program for the development image’s architecture in a private build directory. For the proxy it uses the Podman engine’s architecture. Podman can reuse the wrapper’s package installation step across a source checkout and an installed copy of jailbox. Reuse requires the same development image and declared environment, container program, user ID and jailbox version. A new jailbox version reruns setup, including OpenSSH installation.

## Editor requirements

Both editor servers check for glibc 2.28 or newer on glibc images. On x86-64, use glibc 2.30 or newer for VSCodium. Its native file watcher needs 2.30 and its SQLite module needs 2.29. On Alpine, use `EDITOR=codium` with musl 1.2.3 or newer. VS Code Remote SSH does not support Alpine SSH hosts.

Jailbox checks over SSH before opening the editor. An old or unidentified C library triggers a warning and launch continues. Shell startup settings can affect detection. If the editor fails, use `jailbox shell` or update the development image. Terminal sessions have no editor library requirement.

These thresholds reflect the [tested editor builds](development.md#tested-configurations). Other builds and extensions can need different libraries. The check does not verify every native dependency.

## Recommendations

Pin tool versions and use project lockfiles so a clean build is reproducible. Keep credentials, personal preferences and caches out of the image and build context. Review inherited settings and build triggers such as `ONBUILD`. Build steps run before the sandbox network and file restrictions apply. Use Podman's build secrets for private build inputs.

### Temporary files

Linux keeps `/tmp` and `/var/tmp` in memory and empties both when the sandbox stops. Each can hold at most half the memory of the machine running Podman. Files in both count toward `MEMORY_LIMIT` alongside running programs, so the sandbox can run out of memory even when both directories have space left. Programs can run from `/tmp`.

Raise `MEMORY_LIMIT` if the sandbox needs more memory. For very large temporary files, create a directory in your sandbox home and point `TMPDIR` there before running the tool.

```sh
mkdir -p "$HOME/tmp"
export TMPDIR="$HOME/tmp"
```

Some programs ignore `TMPDIR`. If you use a persistent home, stopping the sandbox leaves these files in place. Remove them when you finish.

### Toolchain workflows

Linux runtime checks verified these workflows over SSH with empty dependency caches, unrestricted networking and the official Debian trixie images. When changing images, check that you can download a dependency, build the project and run it.

| Workflow | Classification | What to do |
|---|---|---|
| Opening Go example with `DEV_TARGET_STAGE=dev` | **Works out of the box** | The development stage points downloads at the managed home. |
| `golang:1.27-trixie` with inherited `GOPATH=/go` | **Works with a documented workaround** | Export `GOPATH="$HOME/go"` before `go mod tidy`, `go build` and running the result. The default module cache under `/go` is read-only. |
| `rust:1.90-trixie` with inherited `CARGO_HOME=/usr/local/cargo` | **Works with a documented workaround** | Export `CARGO_HOME="$HOME/.cargo"` before `cargo fetch`, `cargo build` and running the result. Keep installed binaries on `PATH`. The original registry cache is read-only. |

For a lasting fix set `ENV GOPATH=/home/jailbox/go` or `ENV CARGO_HOME=/home/jailbox/.cargo` in the development stage. Set these defaults after installing shared tools. Leave the home paths empty during the build. A root-run install can leave a new home with a cache the managed user cannot write. Mounting over an installation can hide the compiler. If you use network filtering, allow the registries, mirrors and checksums your project needs.

## Session environment

SSH login shells, remote commands, `jailbox exec`, new-home setup and Remote SSH inherit the final declared image environment automatically, including values from parent stages through `FROM`. Build arguments alone, host and client settings, wrapper additions, runtime overrides and exports from the application entrypoint do not supply image defaults. Direct `podman exec` still uses Podman's environment.

| Names | Who sets them and why |
|---|---|
| `HOME`, `USER`, `LOGNAME`, `SHELL` | The managed account needs its own home, identity and Bash shell. |
| `SHLVL` | Bash tracks shell nesting so SSH commands read `~/.bashrc` normally. |
| `HOSTNAME`, `PWD`, `TERM`, `SSH_*` | The system and session know the machine, current directory, terminal and connection. |
| `JAILBOX_*` | Reserved for jailbox's internal settings. |
| `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME`, `XDG_RUNTIME_DIR` | Leave personal files and runtime state with the user. An image path could hide retained settings or point writes at read-only storage. Shared `XDG_CONFIG_DIRS` and `XDG_DATA_DIRS` still apply. |
| `GIT_DIR`, `GIT_WORK_TREE`, `GIT_COMMON_DIR`, `GIT_INDEX_FILE`, `GIT_OBJECT_DIRECTORY`, `GIT_CONFIG` | These can select another repository, working tree, common directory, index, object store or configuration for Git commands. |
| `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, `ALL_PROXY` and their lowercase forms | With filtering, jailbox supplies the HTTP and HTTPS proxy, bypasses `localhost,127.0.0.1` and empties both fallback proxies. Without filtering, the image supplies all eight if declared. Other settings such as `ftp_proxy` still apply. |

Jailbox skips the reserved names above silently.

Use ordinary shell identifiers. Empty values, line breaks and literal shell characters are preserved. Invalid names, embedded NULs and oversized entries near Linux's 128 KiB per-string limit are omitted with a name-only warning on launch. Use absolute directories in `PATH`, with no empty components or line breaks. A missing or unsafe path leaves the ordinary SSH path in effect and triggers a warning. Keep system tools accessible for image setup too.

Bash startup files can change defaults. Jailbox restores the image search order through `/etc/profile.d` when the distribution resets `PATH`. Later personal changes still apply. Custom profiles that skip that directory may need to restore the tool path themselves.

Review images as code. For example, `BASH_ENV=/etc/startup.sh` can make noninteractive Bash read that file, `ENV` can select a startup file for interactive POSIX shells and `LD_PRELOAD` can load libraries into dynamically linked programs. For `exec` and home setup jailbox delays the image's `BASH_ENV` and `ENV` until the requested program. Its own interpreter and personal SSH startup files can still consume input or print unexpected output. Keep them quiet and avoid reading stdin. You can change session preferences. SSH authentication and tunnel restrictions, [network isolation and relay publication rules](security.md) remain enforced independently.

### Git and retained settings

Other Git variables are inherited. For example, `ENV GIT_EDITOR=vi` selects an editor, and `GIT_AUTHOR_EMAIL` can override your configured email even on commits sent through the relay. Check both author and committer [before committing](development.md#use-git-in-the-sandbox). Use `unset GIT_AUTHOR_EMAIL` to remove an unwanted author override in the current shell.

A tool-specific choice can hide personal settings. If `GIT_CONFIG_GLOBAL` selects a read-only image file, run the following inside the sandbox.

```sh
unset GIT_CONFIG_GLOBAL
git config --global user.name "Agent"
git config --global user.email "agent@example.invalid"
git config --show-origin --get user.email
```

Remove the override in the development image or unset it in the appropriate startup file for future sessions. Setting a variable to an empty string can mean something different to the tool.

On every launch, jailbox checks the noninteractive SSH checkout, fetch and push destinations, and advisory hook names. Warnings about a different checkout, redirected remote, skipped hook or failed check leave the session available. Check `git rev-parse --show-toplevel`, `git remote -v` and `git remote get-url --push --all origin` privately. Inspect `git config --show-origin --get-all remote.origin.pushurl` and URL rewrites. If an unwanted push URL comes from your own global settings, remove it with `git config --global --unset-all remote.origin.pushurl` after checking all entries. For an image override, fix the image or unset the selector. A conflicting local `jailbox-check` remote blocks a fresh launch that would overwrite it. Reuse and resume leave remotes alone.

Recheck destinations after changing branches or startup files. The host controls only transfers that reach the relay. A push to its check endpoint publishes nothing, but a redirected `git push jailbox-check HEAD` could publish elsewhere.
