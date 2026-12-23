# jAilbox

**Run coding agents in your project's development container with less access to your host.**

[![PR checks](https://github.com/francoisnt/jailbox/actions/workflows/pr-checks.yml/badge.svg?event=pull_request)](https://github.com/francoisnt/jailbox/actions/workflows/pr-checks.yml)
[![Latest release](https://img.shields.io/github/v/release/francoisnt/jailbox)](https://github.com/francoisnt/jailbox/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

jailbox wraps your existing development image with SSH access and runs it in a
hardened Podman container. Open your project in VS Code or VSCodium and use its
terminal, tools, and coding agents inside the container.

- **Review agent changes.** In a Git project, work in a separate clone and bring committed changes back to your host when you are ready.
- **Keep your toolchain.** Use your project's Containerfile/Dockerfile or a compatible development image.
- **Reduce host exposure.** A read-only container root, no Linux capabilities, no privilege escalation, and no container-engine sockets.
- **Choose access.** Protect or hide project paths and optionally restrict outbound HTTP(S) to allowed domains.
- **Keep your editor setup.** Separate per-project profiles leave your normal editor settings alone.

Building a script or orchestrator? The same executable provides an
[automation interface](docs/automation.md) to launch, inspect, connect to, and
clean up sandboxes without an editor.

[Quick start](#quick-start) · [Everyday use](#everyday-use) ·
[Development guide](docs/development.md) · [Automation guide](docs/automation.md) ·
[Security guide](docs/security.md)

## Quick start

### 1. Check requirements

You need Linux or macOS on amd64 or arm64, Podman (rootless preferred), Bash
4.4+, OpenSSH client tools, GNU coreutils or compatible utilities, and a
SHA-256 utility. Git projects also need host Git 2.34 or newer by default. For
the editor workflow, install VS Code or VSCodium and its Remote SSH extension.
Your project needs a compatible development image or Containerfile/Dockerfile.
See [full requirements and setup](docs/development.md#requirements).

**Linux runs all integration tests. macOS CI covers portable tests and release
installation. Container and editor behavior on Mac remains unverified.**
[Platform coverage](docs/development.md#tested-configurations) explains the limits.

### 2. Install

```bash
curl -fsSL https://github.com/francoisnt/jailbox/releases/latest/download/install.sh | bash
```

The installer selects the archive for your Linux or macOS host and verifies
its SHA-256 checksum. The archive includes the programs jailbox needs at
runtime. To install a specific release, download its `install.sh` from
`releases/download/vX.Y.Z` using the desired tag.

The `jailbox` command goes in `~/.local/bin`. If that folder is not on your
`PATH`, the installer prints the line to add for your shell. Git also needs
it there for `git fetch jailbox`. To use a folder already on your `PATH`,
set `JAILBOX_BIN_DIR`, for example `curl … | JAILBOX_BIN_DIR="$HOME/bin" bash`.

To try a source checkout instead of a release, run `bash src/install.sh` in
the checkout. It builds missing or outdated programs with Podman; no host Go
installation is needed. Inside jailbox it uses the development image's Go.

### 3. Launch your project

```bash
cd /path/to/your/project
jailbox init
```

`init` creates a commented `jailbox.conf` with every setting and its default,
without overwriting an existing path. If neither the project root nor
`.devcontainer` contains a Containerfile or Dockerfile, it also creates a basic
Debian `Containerfile` with Git, curl, and certificates. Add your project’s
tools there before launching. In a new Git repository, review and commit the
intended files on a branch first.

**Review project settings before launch.** `SETUP_INPUT_SCRIPT`,
`HOST_COMMAND_POLICY` and `GIT_RELAY_PROJECT_CONFIG=true` can run programs
on your host. `GIT_RELAY=direct` allows pushes with your credentials.
Both editor and headless launches ask before granting these permissions.
Check the [scope and duration of approval](docs/development.md#host-permissions).

```bash
jailbox
```

jailbox builds or selects your development image, starts the container, and
opens the project through Remote SSH. Use the editor's integrated terminal to
run your tools inside the container. Subsequent launches reuse a compatible,
healthy sandbox.

Prefer a prebuilt image? Set `DEV_IMAGE=node:22-bookworm` in `jailbox.conf` for a Node.js
development image, or select another [compatible image](docs/development.md#project-image-requirements).

**By default, Git projects have their own sandbox clone.** Start from the top
level of your checkout. The first launch copies committed work, including
unpublished commits, but not staged, unstaged or untracked changes. Launch
configuration and build inputs still come from the host project. Projects
outside Git use a direct mount of the host files instead.

Each new container copies your Git name and email. To pick up changes, run
`jailbox stop` and launch again. See [Git in the sandbox](docs/development.md#use-git-in-the-sandbox)
for which settings apply and how linked worktrees can affect them.

By default, sandbox programs can write to their working tree and send data to the internet.
Read-only files are still readable. Configure the restrictions below before
launch when needed, and read the [security limits](#security-limits).

### 4. Review changes from the sandbox

In a Git project, create a branch in the editor's integrated terminal (for
example, `git switch -c agent-work`), make changes or let your agent work, and
commit them normally. The host working tree stays unchanged.

In your original checkout on the host, run `jailbox review agent-work`.
Omit the name to review the sandbox's checked-out branch. Jailbox shows
the changes that need approval. Type `d` to inspect all prepared changes.
When asked, type `a` to approve. Separately, accept the offer
to bring the exact commit into the host branch of the same name, or fetch and
merge it yourself with Git. Creating the host branch leaves your current
checkout unchanged until you switch branches or merge.

`git fetch jailbox` withholds branches with unapproved review-required
changes. It rechecks the last branch snapshot when the sandbox is stopped.
See the [host review workflow](docs/development.md#review-and-publish-from-the-host).

The default `GIT_RELAY=hold` allows fetching from your configured remotes but
keeps publication on the host. Choose `GIT_RELAY=direct` to allow sandbox pushes
through the host. `GIT_RELAY=off` mounts the host checkout directly and
can expose writable Git metadata. The sandbox can change Git settings and
history, so finding a familiar commit cannot prove this is the same checkout.
See [Git in the sandbox](docs/development.md#use-git-in-the-sandbox) and the
[security guide](docs/security.md) for details.

## Choose what the sandbox can access

Edit `jailbox.conf` to match your project. Choose the paths you need.
With the Git relay, protection can reserve a path that does not exist yet.
Without the relay, declared paths must exist. In Git projects, hidden paths
must be ignored and untracked in the index and current commit in either mode:

```conf
# Protect selected files from modification.
READONLY_PATHS=Makefile,scripts/deploy.sh

# Editable in the relay clone; host review required before publication.
REVIEW_REQUIRED_PATHS=.github/workflows

# Or restrict writes to selected directories; the rest becomes read-only.
WRITABLE_PATHS=src,build

# Reserve private host files or directories (masked without the Git relay).
HIDDEN_PATHS=secrets

# Allow outbound HTTP(S) only to these domains (plus editor bootstrap hosts).
EGRESS_ALLOW=registry.npmjs.org,github.com
```

Add the domains your agent and tools require. Hiding files at runtime does not
exclude them from image builds: keep secrets outside the build context or use
container ignore files. The sandbox clone includes the host repository's
available Git history; hidden-path checks do not remove previously committed
secrets.

See the [configuration reference](docs/development.md#file-configuration-jailboxconf)
for defaults and examples, the [path-policy reference](docs/path-policy.md) for
precedence and recovery after a hidden-path refusal, and the
[security guide](docs/security.md) for network limits. After changing policy,
stop the sandbox and launch again.

## Everyday use

Run commands from the project's directory:

```bash
jailbox                 # Launch or reuse the sandbox and open the editor
jailbox --no-editor     # Launch from jailbox.conf without opening an editor
jailbox status          # Show resource inventory: running, stopped, or absent
jailbox stop            # Remove containers and networks; retain a persistent home
```

To rebuild after editing your Containerfile or to apply changed configuration:

```bash
jailbox stop
jailbox
```

Use your original launch command if you selected a custom configuration or
launched without an editor. Run lifecycle commands one at a time per project.
Stopping disconnects active sessions; if the next launch fails, fix the cause
and retry.

The sandbox's Git clone survives `stop` and relaunch, including uncommitted
work. The home directory persists by default unless you select a
`HOME_SETUP_SCRIPT`.
`EPHEMERAL_HOME=true` makes the home
created for that container generation disposable on stop.

For a fresh home, **save needed home files first**, then run `jailbox reset`.
It stops the sandbox and permanently deletes the home while preserving the
sandbox Git clone. Repeat your original launch with the intended settings to
create the new home and run any configured setup.

Save your work first. **`jailbox --clean`
permanently deletes the sandbox clone (including any unpublished commits and
uncommitted work), home, runtime state, and derived images** as well as its
containers and networks. The host's original checkout remains in place.
See [reproducible home setup and recovery](docs/development.md#reproducible-home-setup).

## Security limits

jailbox uses a read-only container root, drops all Linux capabilities, disables
privilege escalation, and mounts no Docker or Podman socket. SSH uses fresh
client and server keys per container generation and strict host-key checking.
The forwarding service reconnects to the same running container with those
credentials and the original policy. Interrupted requests are never replayed.

Code can still change writable project files and send data to reachable
services. Network filtering is optional; allowed domains can receive data, and
host services listening on bridge-accessible addresses can remain reachable
even with filtering enabled. Containers rely on the Linux kernel and container
runtime for isolation. Persistent home contents remain sandbox-controlled.
An optional `SETUP_INPUT_SCRIPT` runs on the host with your permissions.
With the relay inactive, `HOST_COMMAND_POLICY` lets sandbox programs invoke
the host commands you approve. Those commands run with your host permissions and can
reach files and networks the sandbox cannot. Review both the launch
configuration and the selected policy before enabling forwarding.

With the Git relay enabled, the sandbox cannot write your host `.git`. It
uses your host credentials for relayed transfers without receiving them.
Git transfers through the relay use host networking, outside `EGRESS_ALLOW`.
`GIT_RELAY=direct` grants publication authority under your identity.
The relay checks commits new to each destination and excludes unauthorized
changes to read-only and hidden paths from pushes and host review fetches.
Review-required changes pass only with host approval. Merges can carry
protected changes already in the destination's history.
Interactive host review reads checked Git objects and quotes unapproved
terminal output. The configured host diff viewer runs only when requested.
Approval records what you reviewed in private jailbox state. If you choose
to integrate the work, ordinary host Git performs the update and can run
repository hooks.

Host review and the sandbox's `jailbox-check` remote trust history from the
host checkout and from host remotes as last fetched by the relay. That includes
commits the sandbox placed on those remotes by other means, such as credentials
it can reach through allowed egress.
Review-required paths can be edited and committed in the clone. In `direct`
mode the sandbox can push approved changes to its configured upstreams.
Advisory file permissions help prevent accidental edits in the clone. The file
owner can change them, and Git can replace protected files. The relay enforces
publication independently. Code the sandbox writes can still run in CI or on
your host after a merge. The check remote accepts uploads for inspection and
publishes nothing. It can confirm the ID of a commit from a relay copy or an
object uploaded for a check or review. It serves no objects and reveals no
host-only history. Per-check limits and cleanup of unreferenced objects
eligible after two days leave total relay disk use uncapped.

Read the [security guide](docs/security.md) for the full protections, path rules,
and threat model.

## Guides and help

| Guide | What you will find |
|---|---|
| [Development](docs/development.md) | Configuration, images, editors, recipes, troubleshooting, and tested versions |
| [Automation](docs/automation.md) | Environment-driven core commands, scripts, connection records, lifecycle rules, and compatibility |
| [Security](docs/security.md) | File protections, hidden paths, network filtering, and their limits |
| [Comparison](docs/comparison.md) | Licensing, defaults, file access, networking, and alternatives |

For a launch or connection failure, start with the diagnostic and
[troubleshooting guide](docs/development.md#troubleshooting).
[Report a bug](https://github.com/francoisnt/jailbox/issues) with your jailbox
version, platform, and relevant diagnostics; omit credentials and secrets.
Report suspected vulnerabilities through the
[private security reporting channel](https://github.com/francoisnt/jailbox/security/advisories/new)
instead of public issues.

## Update or uninstall

Re-run the install command to update. It replaces the installed files without
touching project configuration, containers, or images.

**Upgrading from v0.5.2?** Git projects now default to a separate sandbox
clone. Check the [Git requirements](docs/development.md#requirements) and
[hidden-path rules](docs/path-policy.md#requirements-for-every-configured-path).
The [first clone copies committed work](docs/development.md#use-git-in-the-sandbox).
Later host changes reach it through remotes. [Review and publish sandbox
work on the host](docs/development.md#review-and-publish-from-the-host).
Older sandboxes may need `jailbox stop` followed by your original launch,
including any `--config` selection. Stop deletes ephemeral homes and keeps
persistent ones. See [cleanup and retention](docs/automation.md#lifecycle).

Run `jailbox --uninstall` to remove the installation. Existing sandboxes remain.
For full removal, save your work before running `jailbox --clean` in each project
prior to uninstalling. It deletes the home, runtime state and sandbox clone,
including uncommitted work and unpublished commits.
See [uninstall details](docs/development.md#uninstalling), including the fallback
for macOS system Bash.

## License

jailbox is licensed under the [MIT License](LICENSE).
