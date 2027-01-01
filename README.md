# jAilbox

**Give your coding agent a task. You decide what to merge and when to push.**

[![PR checks](https://github.com/francoisnt/jailbox/actions/workflows/pr-checks.yml/badge.svg?event=pull_request)](https://github.com/francoisnt/jailbox/actions/workflows/pr-checks.yml)
[![Latest release](https://img.shields.io/github/v/release/francoisnt/jailbox)](https://github.com/francoisnt/jailbox/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

Say a test fails in your latest commit and you have unfinished edits. With
jailbox, your agent can reproduce the failure, fix it, run the suite and
commit the fix in a separate Git clone. On the host, you can inspect the
commit, decide whether to bring it into a branch and publish it when ready.

jailbox is an open-source tool that runs your development environment
locally in a hardened Podman container. Use a compatible development image
with your project's tools and any coding agent that runs inside it.
No particular agent provider or hosted workspace is required.

- **Your checkout.** A new sandbox clone starts at your
  current host commit, without your pending edits. The host checkout stays
  unmounted, though launch settings and image builds can still use uncommitted
  host files.
- **Your Git access.** The agent can fetch from configured remotes through
  your host without receiving its Git credentials. By default, the host's
  Git relay refuses sandbox pushes to those remotes. Changes to paths you
  mark for review need host approval to pass through the relay.
- **Network access.** Outbound internet access is unrestricted by default.
  The agent can send code to external services or push independently with
  credentials available inside the sandbox. You can
  [restrict outbound access](#choose-what-the-sandbox-can-access).

Building a script or orchestrator? Use the bundled `jailcore`
[automation interface](docs/automation.md) to launch, inspect, connect to, and
clean up sandboxes without an editor.

[Quick start](#quick-start) · [Everyday use](#everyday-use) ·
[Development guide](docs/development.md) · [Automation guide](docs/automation.md) ·
[Security guide](docs/security.md)

## Quick start

### 1. Check requirements

You need Linux or macOS on amd64 or arm64, Podman 4.9.3 or newer (rootless preferred) and OpenSSH client tools.
Installation requires Bash 3.2 or newer and a SHA-256 utility. Launch requires host Git 2.34 or newer. For
the optional editor workflow, install VS Code or VSCodium and its Remote SSH extension.
Your project needs a [compatible development image](docs/image-compatibility.md) or Containerfile/Dockerfile. SSH sessions inherit image settings, including Git preferences.
Jailbox supplies its own Linux helper, so your image needs no Go compiler.
See [full requirements and setup](docs/development.md#requirements).

**Linux runs all integration tests. Releases also run portable and installation
tests on macOS. Container and editor behavior on Mac remains unverified.**
[Platform coverage](docs/development.md#tested-configurations) explains the limits.

### 2. Install

```bash
curl -fsSL https://github.com/francoisnt/jailbox/releases/latest/download/install.sh | bash
```

The installer selects the archive for your Linux or macOS host and verifies
its SHA-256 checksum. The archive includes the programs jailbox needs at
runtime. To install a specific release, download its `install.sh` from
`releases/download/vX.Y.Z` using the desired tag.

The `jailbox` and `jailcore` commands go in `~/.local/bin`. If that folder is not on your
`PATH`, the installer prints the line to add for your shell. Git also needs
it there for `git fetch jailbox`. To use a folder already on your `PATH`,
set `JAILBOX_BIN_DIR`, for example `curl … | JAILBOX_BIN_DIR="$HOME/bin" bash`.

To try a source checkout instead of a release, run `bash install.sh` in
the checkout. The installer uses `sort -z` on the host to check for changes
and Podman to build missing or outdated programs. The host needs neither Go
nor Python for this build. Inside jailbox it uses the development image's Go.

### 3. Launch your project

```bash
cd /path/to/your/project
jailbox init
```

`init` creates a commented `jailbox.conf` with every setting and its default,
without overwriting an existing path. If neither the project root nor
`.devcontainer` contains a Containerfile or Dockerfile, it also creates a basic
Debian `Containerfile` with Git, curl, and certificates. Add your project’s
tools there before launching. Launch from the top level of a Git checkout.
For a new project, run `git init`, review what you want to include and make
a first commit on the current branch. Jailbox leaves those steps to you.

**Review project settings before launch.** `SETUP_INPUT_SCRIPT`
and `GIT_RELAY_PROJECT_CONFIG=true` can run programs
on your host. `GIT_RELAY=direct` allows pushes with your credentials.
Both editor and headless launches ask before granting these permissions.
Check the [scope and duration of approval](docs/development.md#host-permissions).

Choose either workflow. Both start the sandbox and reuse a compatible, healthy session.

**Editor** — Open the project through Remote SSH and run tools in the integrated terminal.

```bash
jailbox
```

**Terminal** — Work without an editor. Open a shell or run a single command from the host.

```bash
jailbox --no-editor
jailbox shell
# Or, from the host
jailbox exec -- pwd
```

Before your first commit, check who Git will record in the sandbox terminal.

```bash
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
```

Jailbox leaves your Git identity to you. If it is missing or wrong, set it
inside the sandbox with your chosen values and repeat the checks.

```bash
git config --global user.name "Agent"
git config --global user.email "agent@example.invalid"
```

See [Git in the sandbox](docs/development.md#use-git-in-the-sandbox) for
overrides and automatic setup. Commit your changes in the sandbox clone
and run `jailbox review` from the host checkout.

Prefer a prebuilt image? Set `DEV_IMAGE=node:22-bookworm` in `jailbox.conf` for a Node.js
development image, or select another [compatible image](docs/image-compatibility.md).

**Each sandbox has its own clone.** Start from the top
level of your checkout. The first launch copies committed work, including
unpublished commits. Staged and unstaged edits and untracked files such as
ignored local settings stay on the host. Launch configuration and build
inputs still come from the host project.

By default, sandbox programs can write to their working tree and send data to the internet.
Read-only files are still readable. Configure the restrictions below before
launch when needed, and read the [security limits](#security-limits).

### 4. Review changes from the sandbox

With the default Git settings, create a branch in the sandbox terminal (for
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
changes. After the first successful update, you can fetch with the sandbox
stopped. If a later update failed, Git warns that branches may be old or missing.
See the [host review workflow](docs/development.md#review-and-publish-from-the-host).

The default `GIT_RELAY=hold` allows fetching from your configured remotes but
keeps publication on the host. Choose `GIT_RELAY=direct` to allow sandbox pushes
through the host.
See [Git in the sandbox](docs/development.md#use-git-in-the-sandbox) and the
[security guide](docs/security.md) for details.

## Choose what the sandbox can access

Edit `jailbox.conf` to match your project. Choose the paths you need.
Path rules can reserve names that do not exist yet.

```conf
# Block publication of changes to these paths.
READONLY_PATHS=Makefile,scripts/deploy.sh

# Editable in the relay clone; host review required before publication.
REVIEW_REQUIRED_PATHS=.github/workflows

# Or restrict writes to selected directories; the rest becomes read-only.
WRITABLE_PATHS=src,build

# Allow these exact hosts plus editor downloads over HTTP (80) and HTTPS (443).
EGRESS_ALLOW=registry.npmjs.org,github.com
```

Check the full list in the launch summary. Add each host your tools need.
Use the [wildcard form](docs/development.md#outbound-hosts) only if you trust
all subdomains too.

Keep secrets outside the image build context or exclude them with container
ignore files. The sandbox can read secrets committed to Git history.

See the [configuration reference](docs/development.md#file-configuration-jailboxconf)
for defaults and examples, the [path-policy reference](docs/path-policy.md) for
precedence, and the
[security guide](docs/security.md#network-enforcement) for network limits. After changing policy,
stop the sandbox and launch again.

## Everyday use

Run commands from the project's directory:

```bash
jailbox                 # Launch or reuse the sandbox and open the editor
jailbox --no-editor     # Launch from jailbox.conf without opening an editor
jailbox shell           # Open a terminal in the running sandbox
jailbox exec -- pwd     # Run one command inside the sandbox
jailbox portal          # Print and open the host folder shared with /portal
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
work. The home directory persists by default.
Only `EPHEMERAL_HOME=true` makes a new home disposable. Stop follows the
setting recorded when the home was created. [Save any files you need](docs/development.md#reproducible-home-setup)
before stopping a sandbox with a disposable home.

To bring out a report, run `cp report.html /portal/` in the sandbox, then
run `jailbox portal` on the host. To send a file in, drop it in that folder
and open it under `/portal` in the sandbox. Changes are immediate both ways.
You can add `/portal` to your remote editor workspace yourself.

The portal survives `stop` and `reset` even with an ephemeral home.
**The host folder belongs to jailbox. `--clean` deletes everything there,
even if you replaced the folder.** Save files you want to keep elsewhere.

Both `jailbox reset` and `jailbox --clean` ask for confirmation and clear this project's remembered host permissions after success.

For a fresh home, **save needed home files first**, then run `jailbox reset`.
It stops the sandbox and permanently deletes the home while preserving the
sandbox Git clone. Repeat your original launch with the intended settings to
create the new home and run any configured setup.

Save your work first. **`jailbox --clean`
permanently deletes the sandbox clone (including any unpublished commits and
uncommitted work), portal, home, runtime state, and derived images** as well as its
containers and networks. The host's original checkout remains in place.
See [reproducible home setup and recovery](docs/development.md#reproducible-home-setup).

## Security limits

jailbox uses a read-only container root, drops all Linux capabilities, disables
privilege escalation, and mounts no Docker or Podman socket. SSH uses fresh
client and server keys per container generation and strict host-key checking.
The Git relay reconnects to the same running container with those
credentials and the original policy. Interrupted requests are never replayed.

**Treat portal files like downloads.** They bypass Git review. A symbolic
link can trick a host program into reading or overwriting a private host
file. The sandbox can change or delete anything in the portal and fill the
host disk. There is no size limit. Move projects out of the portal and
the rest of jailbox’s state folder before launching them.

Code can still change writable project files and send data to reachable
services. Network filtering is optional; allowed domains can receive data, and
host services listening on bridge-accessible addresses can remain reachable
even with filtering enabled. Containers rely on the Linux kernel and container
runtime for isolation. Persistent home contents remain sandbox-controlled.
An optional `SETUP_INPUT_SCRIPT` runs on the host with your permissions.

The sandbox cannot write your host `.git`. It
uses your host credentials for relayed transfers without receiving them.
Git transfers through the relay use host networking, outside `EGRESS_ALLOW`.
`GIT_RELAY=direct` grants publication authority under your identity.
The relay checks commits new to each destination and excludes unauthorized
changes to read-only paths from pushes and host review fetches.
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
| [Security](docs/security.md) | File protections, network filtering, and their limits |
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
touching project configuration, containers, or images. If a sandbox needs
a restart after an update, run `jailbox stop` and repeat your original launch
command, including any `--config` selection. Stopping deletes ephemeral homes
and keeps persistent ones. See [cleanup and retention](docs/automation.md#lifecycle).

Run `jailbox --uninstall` to remove the installation. Existing sandboxes remain.
For full removal, save your work before running `jailbox --clean` in each project
prior to uninstalling. It deletes the home, portal, runtime state and sandbox clone,
including uncommitted work and unpublished commits.
See [uninstall details](docs/development.md#uninstalling) for review remotes that may need manual removal.

## License

jailbox is licensed under the [MIT License](LICENSE).
