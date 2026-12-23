# Development guide

[Home](../README.md) · [Development](development.md) · [Automation](automation.md) · [Security](security.md)

Use `jailbox.conf` to run your project in an editor or launch without opening one.
Start with the [quick start](../README.md#quick-start), then use this guide to
choose an image, configure access, and troubleshoot your session.

- [Requirements](#requirements)
- [Everyday use](#everyday-use)
- [Recipes](#recipes)
- [File configuration](#file-configuration-jailboxconf)
- [How it works](#how-it-works)
- [Project image requirements](#project-image-requirements)
- [Troubleshooting](#troubleshooting)
- [Tested configurations](#tested-configurations)

## Requirements

- **Linux or macOS on amd64 or arm64** with **Podman** (rootless preferred)
- **Bash 4.4 or newer** (`brew install bash` on macOS)
- **GNU coreutils or compatible utilities**, including `realpath` with `-e`,
  `-m`, and `--relative-to`, and `sort -z`. Installation, launch, validation,
  and attachment check these capabilities and refuse with setup instructions
  if they are unavailable.
- `podman`, `ssh`, `ssh-keygen`, and either `sha256sum` or `shasum` (project
  identity is a SHA-256 hash of the project path). Filtered launches require
  an SSH client with `SetEnv` support (OpenSSH 7.8+).
- Git 2.34 or newer on the host when using the default [Git relay](#use-git-in-the-sandbox).
- VS Code or VSCodium with the **Remote - SSH** extension (for the editor
  workflow)
- A project with a `Containerfile`/`Dockerfile` — or a compatible development
  image (see [Project image requirements](#project-image-requirements) and
  [Recipes](#recipes))

**Releases run portable and installation tests on macOS. Container and editor
integration on a Mac remain unverified.** Our hosted Mac CI runners cannot start the Linux VM
that Podman requires. See [Tested Configurations](#tested-configurations).

On macOS, install coreutils and put its commands first on `PATH` before installing
or running jailbox:

```bash
brew install bash coreutils
export PATH="$(brew --prefix bash)/bin:$(brew --prefix coreutils)/libexec/gnubin:$PATH"
```

Add that `export` line to your shell startup file to retain it in new terminals.
On Linux, install your distribution's `coreutils` package if it is missing.
The installer does not install system packages or edit shell startup files.

Release archives include the host program and the Linux programs for amd64 and
arm64 development images. Jailbox selects the program for the development
image's architecture, including when the host emulates that architecture.
To install a source checkout, run `bash src/install.sh`. It builds missing or
outdated programs automatically, using Podman on the host (with a running
Podman machine on macOS) or the development image's Go inside jailbox. No host
Go installation is needed. The build uses the Go series named in `src/go.mod`,
such as 1.27.x for `go 1.27`. To build without installing, run
`bash scripts/build-programs.sh`; existing binaries are replaced only after
compilation succeeds. Release installations use prebuilt programs.

## Everyday use

Run these commands from your project directory:

```bash
jailbox                       # Launch or reuse the sandbox and open the editor
jailbox --no-editor           # Launch from the same file without opening an editor
jailbox --config PATH         # Use a selected configuration file and open the editor
jailbox --config jailbox.conf validate  # Check file configuration and local inputs
jailbox status               # Report resource inventory, not connection readiness
jailbox stop                 # Remove containers and networks; keep a persistent home
```

Run lifecycle commands one at a time for each project. Stopping, resetting or cleaning a
sandbox disconnects its editor and terminal sessions.

After changing configuration or updating jailbox, run `jailbox stop` followed
by your original launch command, including any `--config` selection. Use
`jailbox up` only with the matching machine environment. Use the same sequence to rebuild after editing
your Containerfile: launching an existing sandbox alone does not rebuild it.
If the new launch fails, the previous sandbox is already gone; fix the cause
and launch again. Builds use local caches and do not guarantee fresh registry
images.

The home directory normally persists between launches, including editor servers
and installed user tools. With `EPHEMERAL_HOME=true`, stop deletes the home.
Stop follows the policy recorded when the home was created.

To replace a persistent home, **save needed home files first**, then run
`jailbox reset`. It stops the sandbox and permanently deletes the entire home.
The sandbox Git clone survives both stop and reset, including uncommitted
edits and unpublished commits. Neither command prompts. See
[home setup](#reproducible-home-setup) for relaunch instructions.

Save your work before full cleanup. `jailbox --clean` permanently deletes the
project's home, sandbox clone (including unpublished commits and uncommitted
work), runtime state, containers, networks, and derived images.
See the [lifecycle reference](automation.md#lifecycle) for exact retention,
inspection, and recovery rules.

### Host permissions

Both `jailbox` and `jailbox --no-editor` ask before granting host access.
Type `yes` or `y` to allow the requested access. Enter or end of input
stops launch. Check the files before answering, especially if the project
was previously writable by a sandbox.

- Review both setup scripts together. Changing either path or either
  file's contents requires fresh approval. Setup still runs only for a new home.
- The `HOST_COMMAND_POLICY` prompt shows up to 20 allow rules with their
  line numbers, command names and argument counts. It reports any remaining
  rules. Check the file for the exact arguments, patterns, insertions,
  logging and fallback settings. Argument values can contain credentials.
  Changing the path or file contents requires fresh approval.
- With `GIT_RELAY_PROJECT_CONFIG=true`, review the host repository's Git
  connection settings and included files. They can run host programs
  during transfers, including fetches started by `jailbox review`. Jailbox
  [remembers a fingerprint of these settings](security.md#host-permissions)
  even if they contain credentials. Changing a replayed setting requires
  fresh approval.
- With `GIT_RELAY=direct`, check the push destinations and any extra
  rights in `GIT_RELAY_ALLOW`. Jailbox hides sensitive details and asks
  on every launch or reuse if a destination could include credentials.
  For reusable permission, use an ordinary repository address with a
  separate SSH agent or credential helper.

Jailbox remembers decisions for this physical project path in
`${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/permissions/`. The files
are separate from approvals of Git changes. `stop`, `reset` and `--clean`
leave these permissions in place. To revoke one, stop the sandbox and
remove the corresponding file named with the project ID and permission.
A changed running policy or push destination can require a stop and fresh
launch. Save work in an ephemeral home before stopping.

After launch, check the workspace, host access and publication rights,
network access, and home retention in the summary. By default sandbox
programs can send data to the internet. When filtering is on, the summary
includes editor bootstrap hosts. Git relay traffic uses the host network
outside that filter.

## Reproducible home setup

Set `HOME_SETUP_SCRIPT=scripts/setup-home.sh` in `jailbox.conf` to install
dotfiles, user tools, or settings when jailbox creates a home. Keep system
packages in the Containerfile. Make the script executable and give it a
shebang. It runs as the sandbox user from the project root after readiness
checks pass and before the editor opens, using the sandbox's network policy.

An omitted `EPHEMERAL_HOME` defaults to `true` with a setup script and `false`
otherwise. An explicit `true` or `false` takes precedence. To keep an existing
persistent or legacy home, set `EPHEMERAL_HOME=false`. Keeping it skips
new-home setup even if you add or edit a script.

To run setup on a fresh home, save needed home files first. For an ephemeral
home, use `jailbox stop`, which deletes it. For a persistent home or a corrupt
retention label, use `jailbox reset`. Reset permanently deletes the home and
keeps the sandbox Git clone. Neither command starts a new sandbox.

Before repeating your original launch, check the settings you want for the
**new** home. Set `EPHEMERAL_HOME=false` to keep it across stops or `true` to
discard it on stop. Select the intended setup scripts and repeat any
`--config` selection. For example, if you launched headless with a custom
file, edit that file and run `jailbox --config team.conf --no-editor` again.

With `HOME_SETUP_SCRIPT` set, you can add `SETUP_INPUT_SCRIPT=scripts/setup-input.sh`. Review this script
before selecting or changing it. It runs on the host with your account's
permissions, from the project root with no arguments and empty stdin. Its
stdout becomes the setup script's stdin. Without a provider, setup receives
empty stdin. The scripts define the format and should pin tool versions and
check downloads where reproducibility matters.

An executable `scripts/setup-input.sh` can send an ordinary setting.

```sh
#!/bin/sh
printf '%s\n' 'theme=dark'
```

The executable `scripts/setup-home.sh` can save it in the new home.

```sh
#!/bin/sh
set -eu
umask 077
mkdir -p "$HOME/.config/dev-tools"
cat > "$HOME/.config/dev-tools/settings"
```

For credentials, let the host script retrieve them and send them on stdout.
Keep secrets out of both scripts' diagnostics and the sandbox script's stdout.
Sandbox tools may keep credentials in the home after setup. Review the
[host script trust boundary](security.md#home-setup-and-host-input).

Both script paths must stay within the project, with no symlink components
or conflicting hidden paths. Jailbox stages the trusted host scripts outside
the clone; the clone shows its own checked-out files. Use the project working
directory, not the script's own filename, to find project dependencies.

If setup or its input provider fails, fix the cause. If rollback removed the
home, repeat your launch, stopping first only if the diagnostic identifies
remaining resources that need removal. If setup is pending or unverified,
changing retention cannot repair the home. Follow the fresh-home instructions
above using the **recorded** retention. Resolve inspection errors before
deciding whether to delete anything.

### Use Git in the sandbox

When the project root is the top level of a Git checkout or linked worktree,
the sandbox works in its own clone instead of the host checkout. Native Git,
editors and agents commit, branch, fetch and push there as usual, with the
host Git identity. The clone lives in jailbox state outside the project and is
mounted at the project path; the host project and its `.git` are not mounted.
A project outside any checkout keeps the plain project mount. A project root
below a checkout's top level fails launch. These checks and the relay need
host Git 2.34 or newer. For a new repository, review and commit the intended
files on a branch before launching.

When creating a container, jailbox copies only `user.name` and `user.email`
into a read-only Git config. With the relay, each setting comes from the host
checkout and falls back to your global setting. With a direct mount, including
outside Git, jailbox reads only global files and skips includes. Git inside a
directly mounted checkout can still use its local settings. Jailbox omits
unavailable fields and mounts nothing if both are missing.

Reusing or resuming a container keeps the same copy. Run `jailbox stop` and
launch again to refresh it. Even with `GIT_RELAY_PROJECT_CONFIG=false`, another
sandbox that can edit shared Git settings through a sibling worktree can
change the name or email copied at the next launch.

The first launch creates the clone from the host's current branch, including
unpublished commits. Only committed work is copied: staged, unstaged and
untracked host changes are not. Launch inputs such as the home setup script
still come from the host project, committed or not. Host commits made later
reach the sandbox only through a host remote. The clone survives `stop` and
relaunch, including uncommitted work. With writable lanes, the
clone's private Git metadata remains writable so commits still work.
Ordinary mount restrictions under `.git` still apply.

If the forwarding connection drops while the sandbox is running, the host
service reconnects in the background. New requests and attachments that
require forwarding fail until the connection returns. If it does not recover,
run `jailbox stop` on the host and repeat the original launch, including any
`--config` selection. Stop keeps persistent homes and deletes ephemeral homes.

Interrupted transfers are never replayed. When the destination's confirmation
is missing, the outcome is unknown. You can safely retry the Git transfer.
An ordinary push reports each branch separately. A push with `--atomic`
preserves Git's all-or-nothing behavior.

If the container was stopped outside jailbox, repeating the original launch can resume it
when forwarding serves only the Git relay. Jailbox retires the old service,
waits for transfers to stop and establishes a fresh connection. A stopped
container using `HOST_COMMAND_POLICY` requires `jailbox stop` followed by the
original launch command.

The clone has the host repository's remotes, under the same names, in its
local Git configuration. Jailbox refreshes their definitions on a new
sandbox launch, preserving unrelated Git settings and removing obsolete
relay-managed remotes. Resuming an existing container keeps its original
remote definitions. With direct publication or repository Git programs,
launch refuses a changed scope. Run `jailbox stop` then repeat the original
launch to apply host-side remote additions, removals or URL changes. Host remote names take precedence
over conflicting local definitions. The relay needs a writable clone
`.git/config`; explicitly protecting it refuses launch rather than bypassing
the protection.
A fetch first updates from the remote with host credentials;
the sandbox never sees them. `GIT_RELAY` chooses what pushes do:

- `hold` (default): pushes to host remotes are refused. Review the sandbox's
  work on the host instead, then publish it there, for example after signing.
- `direct`: pushes publish to the host remote with host credentials. The
  remote's permissions and branch protection apply. Pushes appear in the host
  repository after a normal `git fetch`.
- `off`: the host checkout is mounted directly and Git metadata can be writable. See
  [the security implications](security.md#git-relay).

Pushes refuse branch deletion, forced updates of the remote's default branch,
and tags, unless `GIT_RELAY_ALLOW` lists `delete`, `force-default` or `tags`.
Hidden paths must be ignored and untracked on the host in both Git modes.
See the [path-policy reference](path-policy.md) for requirements and recovery.
The relay applies the [publication rules](path-policy.md#publication) to each
new commit. Review-required changes need host approval for fetches from
the review remote, explicit checks and direct pushes. Each destination
checks its own trusted history. A forced update applies only if the
destination still has the value the sandbox saw; `--force-with-lease` keeps
its meaning. The sandbox sees each ref's result and a short reason; push from
the host to see a provider's detailed explanation or links. A remote whose
push address differs from its fetch address must reach the same repository.

Before handing off work in either relay mode, run this in the sandbox.

```bash
git push jailbox-check HEAD
```

The check uses the same publication rules as a host review fetch. It
reports changes that still need host approval separately from prohibited
read-only or hidden changes. A pass covers only the commits you push.
It publishes nothing. A real push or later fetch can still refuse the work.
A plain check push looks for shared history using local and remote-tracking
branches. Add `-c push.negotiate=true` before `push` to negotiate the exact
commits, including tags or specific object IDs.
Objects left by a refused push to a real remote may be uploaded once more
to the check remote.

Keep `jailbox-check` free in both the host checkout and the sandbox's Git
configuration. Rename a conflicting host remote before launching. If launch
reports a sandbox-side collision, it prints the path to the clone's Git
configuration file. Use a text editor on the host to rename or remove the
`[remote "jailbox-check"]` section in that file or the included file that defines
it. Then repeat the original launch, including any `--config` selection.

`git fetch --all` skips the check remote, and an explicit
`git fetch jailbox-check` succeeds with no refs. A plain check push leaves no
remote-tracking branch. `git push -u jailbox-check` or choosing it in an
editor's Publish Branch picker records it as the upstream and still publishes
nothing.

#### Relay disk use

Under `${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/projects/<project-id>/git-relay/`,
the sandbox clone, a mirror for each host remote and separate repositories
for incoming, checked and retained review objects can each store copies of
the same history. This keeps unchecked submissions separate from the history
served to host Git. Fetches, pushes, checks and reviews can grow these stores.
`stop` keeps them, including pending reviews and saved approvals.

Automatic Git maintenance can reclaim unreferenced cache objects after two
days. A later review preparation expires pending reviews older than seven
days. Reachable history remains and approvals do not expire. There is no
total size limit. If storage fills up, free space on the affected filesystem
while keeping the clone and relay files intact. They may contain your only
copy of unpublished work.

### Review and publish from the host

With the sandbox running and the relay active, commit the work and run this
from the original checkout on the host.

```bash
jailbox review agent-work
```

Name any sandbox branch, or omit the name to review the branch checked out in
the sandbox. If the sandbox has a detached HEAD, name a branch explicitly.
Jailbox checks the new commits and skips ones already approved for the current
path policy. The terminal initially shows diffs only for review-required
changes, including changes reverted in later commits. It shows the branch,
candidate and counts first. It refreshes
the relay's copies of host remotes first. If a remote is unavailable,
jailbox reports that it is using its last copy.

Type `d` or `diff` to inspect all prepared changes in the terminal, including
at the integration prompt. For an external viewer, type `w` or `view-all`
for all changes, or `v` or `view-review` for the changes requiring approval. Both need a host Git
difftool that supports directory comparisons.
Jailbox uses your global and system Git difftool settings and caller
`GIT_CONFIG_*` settings from outside the checkout. The viewer runs in a
private temporary repository, isolated from the project's local and
worktree configuration. Both views use the same commit and parent
comparisons as the terminal and show the original paths.

Before each approval prompt, jailbox lists ordinary file contents it could
not show, with each path and omitted byte size. The viewer reports these
omissions too.

If any comparison needs approval, type `a` or `approve` to record it.
Type `r` or `reject` to decline. Enter and end of input always decline. Once recorded, the approval lets the review-required changes through
the review remote, explicit checks and direct pushes. To apply changes to
launch inputs, merge them into the host checkout and relaunch the sandbox.

Ordinary and already approved work skips the approval prompt. In either
case, answer `y` or `yes` at the separate offer to fetch and bring the exact reviewed commit
into the host branch of the same name. It checks that the branch served by
that fetch contains the commit. Creating a host branch does not switch
to it, so your current files stay unchanged. Switch to that branch or merge
it to see the changes. For an existing branch, jailbox can merge into the
current checkout or fast-forward an unchecked-out branch with Git 2.35 or newer.
If you decline, Git is too old for the fast-forward, or Git needs a merge in a
different checkout, jailbox prints the commands to use.

Ordinary Git hooks, conflicts and refusals apply. Integration failures
are reported separately. A completed review returns status 0 even if
integration fails or no approval was needed. Resolve merge conflicts,
stage the fixes and run `git commit`. For other
failures, address the reported problem and run `jailbox review` again.

You can also fetch and merge from the host yourself. Use the
`jailbox-<worktree>` remote in a linked worktree.

```bash
git fetch jailbox
git log main..jailbox/agent-work
git merge jailbox/agent-work
```

Publish with ordinary host Git when ready. In direct mode, the sandbox can
also push approved work under the relay's publication rules.

A sandbox merge can keep protected files as they appear in trusted upstream
history when its selected parent comparison passes the relay checks. All
other new commits still receive their own checks.

Git can update protected paths in the same sandbox. Jailbox restores
advisory file permissions at launch and after common Git operations when
the image has Git 2.54 or newer. That version also checks the staged content
before a commit, including when you finish a merge with `git commit`.
The hook allows work that only needs approval so you can commit it for
review. Automatic merge commits and older Git still need the manual check.
A lost relay connection can temporarily block commits while the relay
reconnects. If it stays unavailable, follow the
[relay recovery steps](#use-git-in-the-sandbox).

Use `git commit --no-verify` to commit anyway or `git commit --amend --no-verify`
to fix the last commit. Both commands also skip the project's `pre-commit`
and `commit-msg` hooks. The relay still enforces publication rules.

VS Code and VSCodium show protected files as read-only in the isolated
jailbox profile. See
[local file permissions and the launch rules](path-policy.md#filesystem-access).

An ordinary review fetch leaves your local branches and working tree in
place. The relay withholds branches with unapproved or prohibited changes
and reports the commits and paths. Use `git fetch --prune jailbox` to remove
tracking refs for withheld branches fetched earlier. When the sandbox is
stopped, the relay rechecks the last branch snapshot using current trust
and approvals and the path policy of the last relay launch.

The review remote is read-only. If Git already has a conflicting remote
name, launch reports it and skips registration. Resolve the conflict and
stop and relaunch with the relay. The installer places `git-remote-jailbox`
beside `jailbox`. Launch warns if the helper is missing from `PATH`.
`jailbox --clean` removes the review remote, its tracking refs and approvals.
`jailbox --uninstall` offers to remove each project's review remote.

Upstream operations use your user-level Git and SSH configuration and the
credentials available where you launched the sandbox. They never prompt.
Credentials made available later, such as an SSH agent started afterwards,
apply from the next launch. The host repository's own settings, such as
`includeIf "gitdir:"` rules or project credential helpers, apply only with
`GIT_RELAY_PROJECT_CONFIG=true`, which is also needed for addresses that run
a program, such as `ext::` or `<helper>::`. This setting is unsupported while
another sandbox can write the host Git configuration. See the
[worktree risks](security.md#git-relay).

Hooks run in the sandbox as in any clone: hooks installed by project tooling
or the home setup script apply there, hooks only in the host `.git/hooks` do
not. The relay does not sign commits. General host command forwarding is
unavailable with the relay.

### Forward selected host commands

Host command forwarding requires an inactive Git relay. To keep the relay,
leave forwarding disabled. `GIT_RELAY=off` mounts the host checkout directly
and can expose writable Git metadata. If you accept this risk, disable
the relay for Git projects and set `HOST_COMMAND_POLICY=jailbox.host-policy`
in `jailbox.conf`. Make each approved executable available on the host's `PATH`. This policy permits
`notify-send "Build finished"` inside the sandbox.

```text
[notify-send]
allow {{.*}}

[git log]
insert --oneline
allow main
```

This also permits `git log main`, run on the host as
`git log --oneline main`. A section header names a command and optionally
literal leading arguments. `allow` matches the remaining arguments of the
original invocation; an empty `allow` permits the header alone. Any matching
rule permits the request. The host adds literal `insert` arguments after
matching header words, from the shortest matching header to the longest.
Repeated headers combine their rules and insertions in file order. Sections
without `allow` rules can supply inherited insertions and settings, but do not
grant permission or create a wrapper by themselves.

Spaces and tabs separate arguments. Single quotes are fully literal; double
quotes group text while keeping backslash escapes and `{{regex}}` active.
Use `''` for an empty argument. Outside single quotes, backslash makes the
next character literal. A regex matches part or all of a single argument and
uses byte-oriented POSIX extended syntax in the C locale. Dot matches newlines.
Group repetition expressions near the closing delimiter, as in
`{{([0-9]{2})}}`. A line-ending backslash at an argument boundary joins the
next line of a section statement; headers cannot continue. Blank lines and
lines starting with `#` can appear between statements. Inline `#` is literal.
The former one-line policy format is not accepted. Policies are limited to
32 KiB, argument patterns to 512 bytes, and matching runs with a deadline.

Each section may set `fallback true` (default) or `fallback false`, and
`log none` (default), `log unmatched`, or `log all`. Settings come from the
longest matching header that sets them, then shorter headers, regardless of
which `allow` rule matches. Conflicting settings in repeated headers are errors.

Insertions also follow the longest header's leading words, not the rule that
permits the invocation. Options before a subcommand select a shorter header;
command-wide settings and insertions belong in `[COMMAND]`. Inserted arguments
precede the remaining original arguments, so a program honoring the last of
conflicting options may let a permitted later argument override an insertion.
A regex matching an arbitrary argument can also match an option. Prefer a
literal `--` before free values where the program supports it, or a pattern
that cannot start with `-`.

Jailbox puts wrappers for approved names first in the sandbox's normal `PATH`.
It refuses names that collide with required helpers or are shadowed by shell
builtins. Use an explicit sandbox executable path to run the local version.
Outside the project, wrappers run the local executable directly. Inside the
project, unmatched commands and calls from hidden directories run locally
with their original arguments, environment, working directory and streams,
unless fallback is disabled. If the local executable is missing, the error
includes the host refusal. Other host errors, broken connections and host
command exits never trigger a local retry.

Forwarded commands run from the corresponding validated project directory on
the host. Relative paths are interpreted there; absolute arguments keep their
original spelling. The host program receives pipes for stdin, stdout and
stderr, so pipelines and exit statuses work. Signals such as Ctrl-C reach the
host program and its process group. Interactive terminal programs require a
separate design. When both output streams are terminals, `[HOST]` appears once
on stderr before command output; captured output and local calls are unchanged.

When enabled, match logging stores UTC timestamps, project-relative working
directories, original command arguments and match results in
`projects/<project-id>/policy-matches.csv` under the host state root (normally
`~/.local/state/jailbox/`). An empty directory field means the project root.
The private CSV log is capped at 1 MiB, dropping oldest records and skipping
records too large to fit. It survives stops, relaunches and failed-launch
rollbacks; `jailbox --clean` removes it. Logging does not prove a program ran,
and a logging failure does not change the command result. Arguments may
contain credentials, so logging is off by default.

Use `jailbox stop` followed by your launch command to apply policy edits.
Reconnection keeps the launch policy and never repeats an interrupted command.
Its effects may already have taken place. See the
[recovery instructions](#use-git-in-the-sandbox) and
[host forwarding security rules](security.md#host-command-forwarding).

### Updating

Re-run the [install command](../README.md#quick-start) to get the latest published release. It cleanly replaces the previous install
and never touches your `jailbox.conf`, containers, or images.

### Uninstalling

```bash
jailbox --uninstall
```

This removes the installed files, the `jailbox` command and the
`git-remote-jailbox` link. It lists the `jailbox` Git remotes it registered in
host repositories and removes them only if you agree. Project
containers and images remain. For full removal, save your work before running
`jailbox --clean` per project before uninstalling. It deletes the home, runtime
state and sandbox clone, including uncommitted work and unpublished commits.

If modern Bash is unavailable, run the installed copy of
`install.sh --uninstall` directly; the installer remains compatible with the
macOS system Bash 3.2.

## Recipes

### Run an AI coding agent with egress control

The setup jailbox is built for. Run `jailbox init`, then edit `jailbox.conf`
in the project root to allow only the hosts your agent and toolchain need —
everything else is blocked at the network level:

```conf
# Claude Code + npm toolchain (check your agent's docs for its endpoints):
EGRESS_ALLOW=api.anthropic.com,claude.ai,statsig.anthropic.com,sentry.io,registry.npmjs.org,github.com
```

Launch with `jailbox`, open the integrated terminal, and run your agent
there. Requests to hosts outside the allowlist fail; see
[Troubleshooting](#troubleshooting) for how to spot and allow a blocked
domain. Without `EGRESS_ALLOW`, the container has unrestricted outbound
access — the rest of the hardening still applies, but for agent work the
allowlist is strongly recommended.

### Project without a Containerfile

Point jailbox at a [compatible development image](#project-image-requirements)
by adding one line to the generated config:

```bash
jailbox init
echo 'DEV_IMAGE=node:22-bookworm' >> jailbox.conf
jailbox
```

### Protect project files

Use review-required paths for files the host or CI later executes, so
sandbox edits can be committed but must be reviewed on the host before
publication. Use read-only paths when you want accidental edits to fail
immediately. The relay also excludes read-only changes from host review
fetches. See the [complete path policy](path-policy.md).

```conf
READONLY_PATHS=Makefile,.husky,scripts/deploy.sh
REVIEW_REQUIRED_PATHS=.github/workflows
```

## File configuration (`jailbox.conf`)

Every file-driven launch requires a `jailbox.conf` in the project root.
`jailbox init` creates a commented template containing every supported setting
with its default value. A `# OR` separates using an existing image from the
Containerfile build settings. The path-protection section starts with:

```conf
# Comma-separated paths, relative to the project root.
# jailbox.conf and the selected Containerfile receive automatic review protection.
READONLY_PATHS=
```

When neither the project root nor `.devcontainer` contains a Containerfile or
Dockerfile, `init` also creates a Debian Containerfile with Git, curl, and
certificates. Add language runtimes and other project tools to its package list,
or set `DEV_IMAGE` to use a prebuilt image instead. Existing build paths, including
symlinks, are left untouched. Both new files are prepared before publication;
a publication failure removes files created by that invocation.

`init` refuses to overwrite any existing file or other filesystem object and
requires neither Podman nor an absent sandbox. It suggests existing `.env`,
`.git/hooks`, `.git/config`, `AGENTS.md`, `CLAUDE.md`, and `.github/workflows`
paths, in that order, as comments. Add chosen paths to the single comma-separated
`READONLY_PATHS=` assignment; suggestions do not enable protection themselves.
Protecting `.git/hooks` alone
does not prevent Git-triggered host execution: writable `.git/config` can select
other hooks or commands. Making `.git/config` read-only prevents in-sandbox
`git config --local` updates.

Configuration uses strict `KEY=value` lines (no shell syntax, values cannot
contain whitespace or ASCII control characters):

Use `jailbox --config PATH`, `jailbox --config PATH --no-editor`,
or `jailbox --config PATH validate` to select a
complete config file. The option must precede the command and is rejected for all other commands. The selected file
replaces rather than merges with the project config. Relative settings still
resolve from the project root. The default `jailbox.conf` is still required when
selecting an external file; it remains an automatic protection anchor.
The selected file is the only file parsed. Both the default and any selected
project-local file receive review protection with the relay and read-only
protection without it, without granting writable exceptions. Actual launch
inputs always come from the trusted host checkout.

Default, selected in-project, and directly selected external config paths
reject a symlink in any supplied path component. Pass the physical path to an
external config directly rather than a symlinked spelling.

| Key | Default | Purpose |
|---|---|---|
| `DEV_IMAGE` | — | Use this image instead of building one |
| `DEV_CONTAINERFILE` | auto-discovered | Containerfile to build the dev image from |
| `DEV_BUILD_CONTEXT` | project root | Build context for `DEV_CONTAINERFILE` |
| `DEV_TARGET_STAGE` | final stage | Multi-stage build target to use as dev image |
| `MEMORY_LIMIT` | `4g` | Development container memory limit (Podman `--memory` value) |
| `CPU_LIMIT` | `2` | Development container CPU limit (Podman `--cpus` value) |
| `PIDS_LIMIT` | `256` | Development container process/thread limit (Podman `--pids-limit` value) |
| `EPHEMERAL_HOME` | `true` with setup, otherwise `false` | Exact lowercase `true` or `false`. `true` deletes the home on stop. Empty or other values are invalid. |
| `HOME_SETUP_SCRIPT` | — | Executable project-relative script run in a newly created sandbox home |
| `SETUP_INPUT_SCRIPT` | — | Executable project-relative host script whose stdout supplies setup input |
| `HOST_COMMAND_POLICY` | — | Project-relative file granting selected host command invocations; only with inactive relay |
| `GIT_RELAY` | `hold` | `hold`, `direct` or `off`; how sandbox Git reaches host remotes. See [Git in the sandbox](#use-git-in-the-sandbox) |
| `GIT_RELAY_ALLOW` | — | Comma-separated pushes `direct` allows: `delete`, `force-default`, `tags` |
| `GIT_RELAY_PROJECT_CONFIG` | `false` | Exact lowercase `true` applies the host repository's own Git connection settings to relayed transfers |
| `EDITOR` | `codium`, then `code` | Editor preference (`codium` or `code`); frontend-only, file-exclusive key |
| `EGRESS_ALLOW` | unset (unrestricted) | Comma-separated domain allowlist; enables egress control |
| `READONLY_PATHS` | — | Comma-separated project paths mounted read-only during normal development |
| `REVIEW_REQUIRED_PATHS` | — | Paths editable in the relay clone but requiring host publication |
| `PROTECTION_ANCHORS` | — | Additional automatic review protection without granting write access |
| `WRITABLE_PATHS` | — | Comma-separated project paths allowed to remain writable; non-empty makes the project base read-only |
| `HIDDEN_PATHS` | — | Comma-separated private host paths; ignored and untracked in Git projects, masked without relay |

Resource-limit values are passed to Podman verbatim; Podman validates them
when the development container starts, so an unsupported value fails at
launch with Podman's own diagnostic. The proxy sidecar's resources are core
policy, not configuration.

Annotated example:

```conf
DEV_IMAGE=node:22-bookworm

# Or build from source:
DEV_CONTAINERFILE=./Dockerfile
DEV_TARGET_STAGE=dev

# Optional editor preference. Defaults to codium when available, then code.
EDITOR=codium

EGRESS_ALLOW=github.com,githubusercontent.com,api.github.com,claude.ai

# Paths to mount read-only during ordinary development.
READONLY_PATHS=Makefile,.husky,scripts/deploy.sh
REVIEW_REQUIRED_PATHS=.github/workflows
```

Alpine-based dev images require `EDITOR=codium`: VS Code Remote SSH does not
support Alpine SSH hosts. See the [tested configurations](#tested-configurations)
matrix for the supported editor/OS combinations.

When `EGRESS_ALLOW` is configured, a bare editor launch automatically adds the
selected editor's Remote SSH bootstrap hosts so the editor can install its
remote server:

- `EDITOR=code`: `update.code.visualstudio.com`, `vscode.download.prss.microsoft.com`, `main.vscode-cdn.net`, `vo.msecnd.net`
- `EDITOR=codium`: `github.com`, `githubusercontent.com`

`jailbox up` and `jailbox --no-editor` do not discover an editor or add bootstrap
hosts; its filtered sandbox contains only the configured allowlist. After an
explicit `jailbox stop`, a bare `jailbox` launch creates a sandbox whose policy
also permits the selected editor's hosts. Without `EGRESS_ALLOW`, both commands
use the ordinary unrestricted network and no allowlist is rendered.

See [network enforcement and its limits](security.md#network-enforcement).

## How It Works

jailbox follows a clean layered approach:

1. **Dev Image** — Uses or builds from your existing `Containerfile`/`Dockerfile`
2. **Wrapper Image** — Adds OpenSSH server, creates the managed `jailbox` user, and installs hardened sshd config
3. **Runtime** — A separate clone for Git projects by default (otherwise the host project), mounted at `/home/jailbox/project` with the configured path protections, plus a home volume governed by the recorded retention policy
4. **SSH & Editor** — Generates project-specific SSH state under
   `~/.local/state/jailbox/projects/` and VS Code/VSCodium user profiles under
   `~/.local/state/jailbox/editor-profiles/`. Both use `XDG_STATE_HOME` instead
   of `~/.local/state` when set. Unset or empty uses the default; relative paths
   are rejected. The profile turns automatic port forwarding off by default;
   forward a port yourself from the editor's Ports view when you need one.
   Settings the sandbox can write override this default; see
   [when ports can still open](security.md#important-realities).

**What remains unavoidable** (due to Remote SSH limitations):
- An OpenSSH server is still required
- A generated SSH config is needed for dynamic ports and proxy settings
- jailbox uses per-project editor profiles to avoid mutating your normal VS Code settings

**What jailbox avoids**:
- Mutating host `~/.ssh/config`
- Mounting host `~/.gitconfig`; only `user.name` and `user.email` are copied into a generated config
- Mounting runtime sockets
- Dynamic sshd_config rewriting
- Overwriting `.vscode/settings.json`

### Project image requirements

- Existing image users (such as `node`) are preserved. jailbox creates its own
  `jailbox` user and group with unused IDs and maps your host identity to them.
  Do not pre-create a `jailbox` user or group or require tools from another
  user's private home.
- Install all tools, language runtimes, and dependencies **globally**
  (system-wide) so they are available to the `jailbox` user.
- Include `bash` (preferred) or a working `/bin/sh`.
- Provide a supported package manager (`apt-get`, `apk`, `dnf`, or `yum`).
- Jailbox starts its own SSH server. Any setup performed by your image's
  entrypoint must be available through the image build or your session setup.
- The installed OpenSSH server must support `SetEnv` (introduced in OpenSSH
  7.8). Wrapper builds check this feature and report an error if unavailable.
  Proxy delivery does not require the newer server `Include` directive.

If your final stage is distroless or production-only, use `DEV_TARGET_STAGE`
to target a proper development stage.

## Troubleshooting

A fresh launch reuses the project's last SSH port when it is free. If the
port is in use, jailbox picks a free one and prints both numbers. The SSH
alias and configuration file path stay the same, so editor connections
follow the change. A stopped container keeps its port when it resumes.
The saved port survives `jailbox stop` and `jailbox reset`. `jailbox --clean` removes it.

Follow the failing command’s diagnostic. Choose the check that fits your question.

- Check file settings and local inputs with `jailbox --config jailbox.conf validate`. Substitute your selected file if needed.
- Check environment settings and local inputs with `jailbox validate`.
- List resource state with `jailbox status`. It reports `absent` after a successful `reset` or `--clean`. If you had a sandbox Git clone, `reset` keeps it and `--clean` deletes it.
- Get manual SSH instructions with `jailbox ssh-config`.

None of these proves attachment readiness. Machine callers can check it with
[`jailbox connection-info`](automation.md#connection-metadata-and-local-validation).
Like plain `jailbox exec` and `jailbox shell`, it needs environment settings
matching the launch policy, including added protections and editor hosts.
Check these before stopping anything. To relaunch, repeat your original
command with the intended settings, including any `--config` selection.

| Symptom | Cause / fix |
|---|---|
| `no Containerfile found` | Set `DEV_IMAGE=<image>` or `DEV_CONTAINERFILE=<path>` in `jailbox.conf` |
| `dev image has no usable shell` / `no supported package manager` | The selected image/stage is production or distroless; set `DEV_TARGET_STAGE` to a dev stage or use `DEV_IMAGE` |
| `managed user 'jailbox' already exists in the dev image` | Remove/rename that user in the dev image; jailbox manages its own user |
| `managed group 'jailbox' already exists in the dev image` | Use a dev image without that reserved group; existing users with other names are preserved |
| Home retention mismatch, corrupt label or incomplete setup | Follow [home recovery](#reproducible-home-setup). Fix inspection failures first. |
| `refusing sandbox reuse` | Follow the stated recovery; `stop` preserves persistent homes and deletes ephemeral homes. See [cleanup risks](#everyday-use). |
| `sandbox convergence failed` | Startup or synchronization began before failure; read the cleanup and retained-resource report before retrying or performing recovery |
| `local SSH port N is in use` during resume | Free the port and launch again to resume the container, or run `jailbox stop` then repeat the original launch to pick a new port. Stop keeps a persistent home and deletes an ephemeral home. |
| `SSH generation is orphaned` | Credentials outlived their container; run `jailbox stop` (which removes them) then your original launch command |
| `SSH state path ... is a symlink` / `is not a directory` | jailbox will not read or delete credentials through a substituted path; replace that path with a real directory, or point `XDG_STATE_HOME` at one, then relaunch |
| A request from inside the container fails in egress mode | Check the proxy log: `podman logs <project>-proxy` (find the name with `podman ps`). Blocked hosts appear as `Proxying refused on filtered domain` — add the domain to `EGRESS_ALLOW`, then use `jailbox stop` followed by your original launch command |
| VS Code cannot connect to an Alpine-based container | VS Code Remote SSH does not support Alpine hosts; set `EDITOR=codium` |
| Editor preflight reports missing binary or Remote SSH extension | Install the named requirement; select `EDITOR=codium` or `EDITOR=code` in `jailbox.conf` |
| Git changes made on the host are absent in the sandbox | The default relay uses an independent clone. The first launch copies only committed work; later updates arrive through your configured Git remotes. See [Git in the sandbox](#use-git-in-the-sandbox). |
| Git push reports hold mode | Commit inside the sandbox, run `jailbox review BRANCH` on the host, then publish with host Git. |
| Git transfer fails through the relay | Check that the corresponding host remote works without prompting, and that credentials were available when jailbox launched. If the host uses repository-specific connection settings, see `GIT_RELAY_PROJECT_CONFIG` in [Git in the sandbox](#use-git-in-the-sandbox). |
| VSCodium's commit graph is empty after publishing a branch although Git history is present | Try **Developer: Reload Window**. This restored the graph in a manual Git relay check without restarting the sandbox; the cause was not established. |
| `sshd did not become ready in time` | Inspect the container log: `podman logs <container-name>` (printed in the error) |
| Editor shows `Unable to watch for file changes` | The Linux kernel running the container has a low `fs.inotify.max_user_watches` limit (jailbox warns below 524288). On the Linux host running Podman — or inside its VM on macOS — raise it persistently: `echo 'fs.inotify.max_user_watches=524288' \| sudo tee /etc/sysctl.d/60-jailbox-inotify.conf` then `sudo sysctl --system`. On macOS, first enter the VM with `podman machine ssh` and run those commands there. Reapply the setting if you remove and recreate the VM. |

## Tested Configurations

CI runs portable tests on Linux for every change, and on macOS for releases:
shell and CLI contracts, configuration, packaging, and installation. These tests use simulated engine/transport behavior
where needed; they do not start a real Podman container or attach a real editor.
The runtime, lifecycle matrix, editor, and relay gates run on Linux hosts only. The
container OS/editor combinations below describe that Linux-host coverage.

The limitation comes from the available CI infrastructure. Linux hosts can run
Podman containers directly; macOS needs Podman Machine to start a Linux virtual
machine first. GitHub's hosted ARM Mac runners are themselves virtual machines,
and [they cannot start another VM inside them (nested virtualization)](https://docs.github.com/en/actions/reference/runners/github-hosted-runners#limitations-for-arm64-macos-runners).
Our current CI setup therefore cannot exercise the real Mac container workflow.
We do not use Intel runners as a workaround: they would require older Podman
versions because [Podman 6 removed Intel Mac support](https://github.com/podman-container-tools/podman/releases/tag/v6.0.0),
and would still leave current Apple Silicon behavior untested. We do not yet
have a dedicated Apple Silicon runtime CI host.

No verified Apple Silicon runtime result is recorded here. VM startup, shared
file ownership and protected mounts, SSH forwarding, egress filtering, home
retention, and actual editor attachment on macOS remain unverified. Passing
portable tests or Linux runtime tests does not establish those Mac behaviors.
Closing this gap requires a Mac host that can run Podman Machine, with recorded
test results for the relevant macOS, architecture, Podman, image, and editor versions.

<!-- BEGIN GENERATED: tested-matrix -->
<!-- Generated by scripts/gen-tested-matrix.sh from versions.env. Edit those, then run: bash scripts/gen-tested-matrix.sh --write -->

The test gates install the exact versions pinned in
[`versions.env`](https://github.com/francoisnt/jailbox/blob/master/versions.env) — editors, Remote SSH extensions, the
VSCodium REH server, and container base images — so a green gate vouches for
this specific matrix. A daily workflow tests the newest published release with
the newest editors and records the result in the release history linked below.

| Container OS | VS Code 1.150.0 | VSCodium 1.143.17232 |
|---|---|---|
| Debian 13 | ✅ | ✅ |
| Alpine 3.25 | — | ✅ |
| Fedora 45 | ✅ | ✅ |

VS Code Remote SSH does not support Alpine SSH hosts; that combination is
covered by VSCodium only.

Remote extensions: `ms-vscode-remote.remote-ssh` 0.128.0
(VS Code), `jeanp413.open-remote-ssh` 0.6.2 (VSCodium).
VSCodium REH server: 1.143.17232 (commit `c072cf642cbbadabefa22f39c58cc902a8b7427f`).
<!-- END GENERATED: tested-matrix -->

The [release history](https://github.com/francoisnt/jailbox/blob/compatibility/releases.csv)
records the tested commit, editor and extension versions, VSCodium server
commit, and development image tags. A `release` row also lists the Bash and
Podman versions observed by the Linux runtime gate. An `editor-check` row
reports a later check of that release with newer editors. Its result is
`pass`, `fail` for a repeated editor test failure or unsupported Go series,
or `error` for a check that could not finish. Earlier canary results are
available in the [historical master records](https://github.com/francoisnt/jailbox/blob/compatibility/master.csv).
macOS coverage remains limited to portable contracts and installation, checked for
releases.

The Linux relay gate tests authenticated Git transfers, credential isolation,
publication policy, host review and recovery with disposable SSH and HTTPS
servers. See the [relay coverage inventory](https://github.com/francoisnt/jailbox/blob/master/tests/core-verification.md#git-relay-coverage)
for CI test scope. The [manual Git relay smoke check](https://github.com/francoisnt/jailbox/blob/master/tests/core-verification.md#manual-git-relay-verification)
records separate evidence from a real provider.
