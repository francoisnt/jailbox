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

- **Linux or macOS on amd64 or arm64** with **Podman 4.9.3 or newer** (rootless preferred)
- **Bash 3.2 or newer** for the installer
- `podman`, `ssh` and `ssh-keygen`. The installer uses `sha256sum` or `shasum`
  to verify downloads.
- Git 2.34 or newer on the host and a Git checkout with a commit on the current branch.
- VS Code or VSCodium with the **Remote - SSH** extension (for the editor
  workflow)
- A project with a `Containerfile`/`Dockerfile` — or a compatible development
  image (see [Project image requirements](#project-image-requirements) and
  [Recipes](#recipes))

Jailbox checks the Podman engine before launch, `shell` and `exec`. On macOS
or a remote connection, check the server with `podman version --format '{{.Server.Version}}'`.
Every development container maps your account to the image user with
`--userns=keep-id:uid=…,gid=…` (Podman 4.3). Filtered networking also assigns a
fixed address with `--network name:ip=…` (4.0). The supported minimum is the
oldest version we can exercise in Linux runtime CI, including filtering.
See [tested configurations](#tested-configurations) for release records.

**Releases run portable and installation tests on macOS. Container and editor
integration on a Mac remain unverified.** Our hosted Mac CI runners cannot start the Linux VM
that Podman requires. See [Tested Configurations](#tested-configurations).

The installer does not install system packages or edit shell startup files.

Release archives include both host commands. The frontend carries the project
templates. Core carries the image files and the Linux programs for amd64 and
arm64 development images. Jailbox selects the program for the development
image's architecture, including when the host emulates that architecture.
For filtered networking, the separate proxy image uses the Podman engine's
architecture. Both image builds check the helper version. If a version check
fails, rebuild the checkout programs or reinstall the release. Your project
image needs no Go compiler to run jailbox.

Building or installing from a checkout requires Bash 3.2 or newer and a host `sort` that
supports `-z` to check whether the programs need rebuilding. If your `sort`
lacks this option, put a compatible version on `PATH` or install a release.
To install a source checkout, run `bash install.sh`. It builds missing or
outdated programs automatically, using Podman on the host (with a running
Podman machine on macOS) or the development image's Go inside jailbox. The host needs
neither Go nor Python for this build. The build uses the Go series named in `go.mod`,
such as 1.27.x for `go 1.27`. To build without installing, run
`just build` or `bash scripts/build-programs.sh` if you do not use Just. Existing binaries are replaced only after
compilation succeeds. From the checkout root, run `export PATH="$PWD/bin:$PATH"`
to use the built commands and their Git helper in the current shell.
Release installations use prebuilt programs.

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
`jailcore up` only with the matching machine environment. Use the same sequence to rebuild after editing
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
edits and unpublished commits. Stop needs no confirmation. Reset asks first and clears remembered host permissions after success. See
[home setup](#reproducible-home-setup) for relaunch instructions.

Save your work before full cleanup. Confirming also clears remembered host permissions after success. `jailbox --clean` permanently deletes the
project's home, portal, sandbox clone (including unpublished commits and uncommitted
work), runtime state, containers, networks, and derived images.
See the [lifecycle reference](automation.md#lifecycle) for exact retention,
inspection, and recovery rules.

### Exchange files

Run `jailbox portal` on the host from the project directory, even while
stopped. It prints the full path and tries to open your file manager.
Use the printed path if you have no desktop or the folder fails to open.

- To send a file in, put `sample.csv` there. Inside the sandbox, run
  `cp /portal/sample.csv .`.
- To get a file out, run `cp report.pdf /portal/` inside the sandbox.
  It appears in the host folder immediately. Treat it like a download.
  [Portal files bypass Git review](security.md#important-realities).

Both sides can change and delete files. You can add `/portal` to your
remote editor workspace yourself. The portal survives `stop` and `reset`
even with an ephemeral home. **Jailbox owns the host folder. `--clean`
deletes everything in it even if you replaced the folder.** Cleanup
removes symbolic links themselves and leaves their targets alone.

A copy that preserves permissions can make the portal inaccessible.
If you cannot list it, restore owner access on the host with
`chmod u+rwx` on the portal directory after checking that it is a real
directory. Full cleanup can delete even unreadable portal contents.

If you deleted or replaced the folder, save any needed files from an
ephemeral home before stopping. Run `jailbox stop`, move any replacement
aside and repeat your launch. A new portal starts empty.

### Replacing a checkout

Jailbox finds a sandbox by the physical path of the project. To recognize
the directory itself, it saves its file number (inode) and creation time
outside the checkout. Linked worktrees have separate sandboxes. Cloning
again at the same path, restoring a backup or moving to another disk and
back can give you a different directory, even for the same repository.

If the directory differs or saved state lacks its record, launch, `shell`
and `exec` ask whether to keep using the sandbox. They refuse unless both
standard input and standard error are terminals. Piped command input stays
untouched.

- **No, Enter or end of input** leaves everything unchanged. Put the original
  checkout back or save your work and run `jailbox --clean` to start fresh.
  This deletes unpublished work too.
- **Yes** keeps the sandbox and records the new directory immediately, even
  if the command then fails. It clears remembered host permissions. Launch
  asks for them again. Sandbox Git transfers through the relay, host review
  and `git fetch jailbox` stay blocked until a launch succeeds.

Use `jailbox shell` to save work if the sandbox is healthy and its settings
still match. Otherwise restore the original settings first if you need files
from an ephemeral home. Then run `jailbox stop` followed by `jailbox`. Stop
keeps the clone and a persistent home but deletes an ephemeral home.
Reset keeps the directory record with the clone. Full cleanup removes both.

This check misses a project replaced inside the same directory. On filesystems
without creation times it can also miss a replacement that reuses the inode.
If the record is damaged, check its permissions or restore it from a trusted
backup before retrying.

### Host permissions

Both `jailbox` and `jailbox --no-editor` ask before granting host access.
Type `yes` or `y` to allow the requested access. Enter or end of input
stops launch. Check the files before answering, especially if the project
was previously writable by a sandbox.

- Review both setup scripts together. Changing either path or either
  file's contents requires fresh approval. Setup still runs only for a new home.
- With `GIT_RELAY_PROJECT_CONFIG=true`, review the host repository's Git
  connection settings and included files. They can run host programs
  during transfers, including fetches started by `jailbox review`. Jailbox
  [remembers a fingerprint of these settings](security.md#host-permissions)
  even if they contain credentials. Changing a replayed setting requires
  fresh approval. A fetch address can itself select a host helper, including
  after Git rewrites the URL. Reuse of an active launch checks for address changes.
  A fresh launch after `jailbox stop` can reuse your programs grant even
  if a new fetch address selects a different helper. Check those addresses
  before relaunching. Direct push permission is separate.
- With `GIT_RELAY=direct`, check the push destinations and any extra
  rights in `GIT_RELAY_ALLOW`. Jailbox hides sensitive details and asks
  on every launch or reuse if a destination could include credentials.
  For reusable permission, use an ordinary repository address with a
  separate SSH agent or credential helper.

Jailbox remembers decisions for this physical project path in
`${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/permissions/`. The files
are separate from approvals of Git changes. `jailbox stop` preserves them. Successful `jailbox reset` and `jailbox --clean` clear them. To revoke one, stop the sandbox and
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

`EPHEMERAL_HOME` defaults to `false`. Jailbox skips both scripts on a retained
home, even if you add or edit them.

**Before stopping a sandbox with a disposable home**, copy needed files to
the host. Changing the setting now will not save that home. For example,
from the host project directory, choose a new destination filename and run
the following command while the sandbox is running. Include the same
`--config` selection you launched with.

```bash
jailbox exec -- cat /home/jailbox/notes.txt > "$HOME/saved-notes.txt"
```

Check the saved copy before running `jailbox stop`.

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
empty stdin. Keep the provider in the foreground. Cancelling it also stops
its process group. The scripts define the format and should pin tool versions and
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

Both script paths must stay within the project, with no symlink components. Jailbox stages the trusted host scripts outside
the clone; the clone shows its own checked-out files. Use the project working
directory, not the script's own filename, to find project dependencies.

If setup or its input provider fails, fix the cause. If rollback removed the
home, repeat your launch, stopping first only if the diagnostic identifies
remaining resources that need removal. If setup is pending or unverified,
changing retention cannot repair the home. Follow the fresh-home instructions
above using the **recorded** retention. Resolve inspection errors before
deciding whether to delete anything.

### Use Git in the sandbox

Launch from the top level of a Git checkout or linked worktree with host
Git 2.34 or newer. In a new project, run `git init`, review the intended
files and make a first commit on the current branch. Neither `jailbox init`
nor launch or validation creates a repository or commits your files.

Git, editors and agents work in an independent clone stored outside the
project. Only the clone is mounted at the project path.

Launch works without a commit identity. A retained home can contain an older
`~/.gitconfig`. Check both roles inside the sandbox before committing.

```bash
git var GIT_AUTHOR_IDENT
git var GIT_COMMITTER_IDENT
```

If either is missing or wrong, set your preferences in the sandbox and
repeat the checks. You can do this without resetting your home.

```bash
git config --global user.name "Agent"
git config --global user.email "agent@example.invalid"
```

Clone-local settings can override those defaults. Use `git config --show-origin --get user.name` and the same command
with `user.email` to find the source. Also check Git environment variables
such as `GIT_AUTHOR_EMAIL`, which can override the configured author email.

Reuse and resume keep home settings. With `EPHEMERAL_HOME=true`, `jailbox stop`
deletes them. For automatic setup in each new home, review the
[setup permissions](#host-permissions) and [home retention rules](#reproducible-home-setup).
One option is a dedicated identity in your executable `HOME_SETUP_SCRIPT`.

```sh
#!/bin/sh
set -eu
git config --global user.name "Agent"
git config --global user.email "agent@example.invalid"
```

Alternatively, use an approved `SETUP_INPUT_SCRIPT` on the host to send
only your chosen name and email, one line each.

```sh
#!/bin/sh
printf '%s\n' 'Chosen Name' 'chosen@example.invalid'
```

Pair it with this `HOME_SETUP_SCRIPT`, which reads both lines as data.

```sh
#!/bin/sh
set -eu
IFS= read -r name
IFS= read -r email
git config --global user.name "$name"
git config --global user.email "$email"
```

A new sandbox clone needs complete history. A partial host clone works
if Git can copy the required contents locally. If creation fails, use a
full clone. If your host Git supports `--refetch`, you can instead run
`git fetch --refetch --no-filter origin` in the host checkout and retry.
Replace `origin` with the remote that has the missing contents.

In a shallow host checkout,
run `git fetch --unshallow REMOTE` or use a complete clone. Replace
`REMOTE` with a remote that has the missing history. For example, if
the cut came from `fork`, run `git fetch --unshallow fork` once that
remote has complete history. The default remote may lack those commits.
Existing sandbox clones remain usable.

Launch warns if Git omits a tag or tracking branch. Relaunching keeps
the existing clone and does not import missing refs. In the sandbox,
run `git fetch --tags REMOTE` for a tag or `git fetch REMOTE` for a
tracking branch, naming the remote that has the ref and its full history.
If only the host has the ref, complete the host history and start a new
sandbox clone. Save your work first. A separate host checkout with the
required refs lets you keep the old sandbox. **`jailbox --clean` deletes
unpublished sandbox work and approvals.**

If Git omits a sandbox branch during host fetch or review, run
`git fetch --unshallow REMOTE` in the sandbox and retry. If a host
remote is shallow, ask its administrator to run that command in the
repository on the server against its own complete source, or restore
a complete copy there. Retry transfers or review afterward. A host
`git fetch jailbox` does not contact those servers and can still use
their last completed copies.

The first launch creates the clone from the host's current branch, including
unpublished commits. It also imports all tags and the tracking branches
of served remotes with unambiguous names. Those refs can bring in other
history. Work found only on another local branch stays on the host.
A branch without an upstream works. If Git cannot
read the branch's tracking settings, launch stops before installing the
clone. Fix the host configuration or its permissions and retry.
The clone starts from commits, so staged and unstaged changes and untracked
files, including ignored local settings, stay on the host. Launch inputs
such as the home setup script still come from the host project, committed or not. Host commits made later
reach the sandbox only through a host remote. The clone survives `stop` and
relaunch, including uncommitted work. Even with writable lanes, clone
permission changes skip private Git metadata, including `.git/config`
and `.git/hooks`. See [path policy](path-policy.md).

If the Git relay connection drops while the sandbox is running, the host
service reconnects in the background. New requests and attachments that
require the relay fail until the connection returns. If it does not recover,
run `jailbox stop` on the host and repeat the original launch, including any
`--config` selection. Stop keeps persistent homes and deletes ephemeral homes.

Interrupted transfers are never replayed. When the destination's confirmation
is missing, the outcome is unknown. You can safely retry the Git transfer.
An ordinary push reports each branch separately. A push with `--atomic`
preserves Git's all-or-nothing behavior.

If the container was stopped outside jailbox, repeating the original launch can resume it.
Jailbox retires the old service, waits for transfers to stop and establishes a fresh connection.

The clone has the host repository's remotes, under the same names, in its
local Git configuration. Jailbox refreshes their definitions on a new
sandbox launch, preserving unrelated Git settings and removing obsolete
relay-managed remotes. Resuming an existing container keeps its original
remote definitions. With direct publication or repository Git programs,
launch refuses a changed scope. Run `jailbox stop` then repeat the original
launch to apply host-side remote additions, removals or URL changes. Host remote names take precedence
over conflicting local definitions. If Git cannot list the remote sections
in a relay copy, launch stops before rewriting that copy's configuration.
A fetch first updates from the remote with host credentials;
the sandbox never sees them. `GIT_RELAY` chooses what pushes do:

- `hold` (default): pushes to host remotes are refused. Review the sandbox's
  work on the host instead, then publish it there, for example after signing.
- `direct`: set up branch protection on the server first. The sandbox can
  rewrite history on any branch the server lets you rewrite. Pushes use your
  credentials and rights, including any right to bypass branch protection.
  Pushes appear in the host repository after a normal `git fetch`.

Branch deletion requires `delete` in `GIT_RELAY_ALLOW`. Creating, replacing
or deleting tags requires `tags`.
The relay applies the [publication rules](path-policy.md#publication) to each
new commit. Review-required changes need host approval for fetches from
the review remote, explicit checks and direct pushes. Each destination
checks its own trusted history. For an allowed branch or tag deletion,
a branch history rewrite or a tag replacement, the relay requires the
destination ref to still point to the exact object it advertised to the
sandbox. If someone moves that ref, fetch and review their change before
retrying. With `git push --atomic`, a stale ref blocks the entire push.
Otherwise independent updates can succeed. Ordinary branch fast-forwards
can still include an intervening tip. The relay cannot reproduce every
client-side lease on its separate push to the destination.

The sandbox sees each ref's result and a short reason. Push from
the host to see a provider's detailed explanation or links. A remote whose
push address differs from its fetch address must reach the same repository.

When a branch changes from `a` to `a/b` or back, an old tracking branch
can block the new name. Run `git fetch --prune origin` in the sandbox
(substitute your remote) or `git fetch --prune jailbox` on the host.
Pruning removes stale tracking branches for that remote.

Before handing off work in either relay mode, run this in the sandbox.

```bash
git push jailbox-check HEAD
```

The check uses the same publication rules as a host review fetch. It
reports changes that still need host approval separately from prohibited
read-only changes. A pass covers only the commits you push.
The relay's check endpoint publishes nothing. A manual push redirected
elsewhere can publish. If jailbox warns about the checkout or a destination,
inspect `git rev-parse --show-toplevel --absolute-git-dir` and
`git remote get-url --push --all jailbox-check` in the shell you will use.
Look for extra push URLs or URL rewrites before pushing. These commands
can display private addresses. A real push or later fetch can still refuse the work.
A plain check push looks for shared history using local and remote-tracking
branches. Add `-c push.negotiate=true` before `push` to negotiate the exact
commits, including tags or specific object IDs.
Objects left by a refused push to a real remote may be uploaded once more
to the check remote.

If a check exceeds the 128 MiB upload limit after the relay rebuilt its
storage, fetch a remote that has the shared history in the sandbox or
run `jailbox review` on the host with the sandbox running. Retry the check
afterward.

Keep `jailbox-check` free in both the host checkout and the sandbox's Git
configuration. Rename a conflicting host remote before launching. If launch
reports a sandbox-side collision, it prints the path to the clone's Git
configuration file. Use a text editor on the host to rename or remove the
`[remote "jailbox-check"]` section in that file. Then repeat the original launch, including any `--config` selection.

`git fetch --all` skips the check remote, and an explicit
`git fetch jailbox-check` succeeds with no refs. A plain check push leaves no
remote-tracking branch. `git push -u jailbox-check` or choosing it in an
editor's Publish Branch picker can record it as the upstream.

If an interactive login profile exits before you get a prompt, use
`jailbox exec -- mv /home/jailbox/.bash_profile /home/jailbox/.bash_profile.disabled`
for a broken Bash profile. Choose an unused backup name. Open a new shell
and repair the saved file. This keeps your home and unpublished work.
If even noninteractive SSH is broken, use `podman exec` on the running
development container with an absolute program path such as `/bin/mv`
to move the offending file aside. Avoid `reset` and `--clean` during recovery.

#### Relay disk use

Under `${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/projects/<project-id>/git-relay/`,
the sandbox clone, a mirror for each host remote and separate repositories
for incoming, checked and retained review objects can each store copies of
the same history. This keeps unchecked submissions separate from the history
served to host Git. Fetches, pushes, checks and reviews can grow these stores.
`stop` keeps them, including pending reviews and saved approvals.

Automatic Git maintenance can reclaim unreferenced cache objects after two
days. After a failed remote refresh, the relay skips cleanup of that
mirror until a refresh succeeds so review can still use the previous
copy. A later review preparation expires pending reviews older than seven
days. Reachable history remains and approvals do not expire. There is no
total size limit. If storage fills up, free space on the affected filesystem
while keeping the clone and relay files intact, then repeat the command. They
may contain your only copy of unpublished work.

The relay allows 64 MiB each for the record of a remote's branches and
tags and for the trusted history of a check. If either record would be
larger, the operation stops and leaves the previous record intact.

#### Relay cache recovery

After an interruption, the next fresh relay launch removes abandoned
temporary repositories. It keeps `.recovery-*` directories and warns if a
`.mirror-view-*` directory contains a previous copy named `seed`. Keep
that directory until you have fetched the remote again and verified that
you no longer need the old history. If the sandbox clone is missing and
a previous branch refresh was incomplete, launch saves the incoming
repository in a reported `.recovery-*` directory. Inspect it for
unpublished commits before deleting it.

If the relay cannot inspect a cache, it stops the operation. Check the
folder named in the host error. If you saw only a sandbox error, retry
the operation from the host with `jailbox review BRANCH` or `git fetch jailbox`
as appropriate, or stop and repeat the original launch. Restore access to
the files and their parent directories, check free space and retry first.
A failed branch update serves nothing. After `jailbox stop`, you can still
[fetch the available branches](#review-and-publish-from-the-host) if this
copy completed at least one update. A new copy, including a replacement
for a damaged one, needs a successful update with the sandbox running.

If the failure persists, for example because the cache has a malformed
Git configuration, keep the sandbox clone in place. **Do not run
`jailbox --clean`. It deletes unpublished work and approvals.**

1. Save anything needed from an ephemeral home, then run `jailbox stop`.
   Finish or close all host reviews and Git transfers for the project.
2. On the host, move only the named cache directory into a private backup
   directory outside the relay and the project, accessible only to you.
   Leave `clone`, approvals, locks and all other caches alone.
3. Repeat the original launch. Fetch the affected remote in the sandbox
   to refresh a `mirror-…` cache. For `incoming` or `served`, run
   `git fetch jailbox` on the host while the sandbox is running. An old
   snapshot may be unavailable until you refresh, and the new snapshot
   reflects current branches. For `retained-reviews`, repeat pending
   reviews with `jailbox review BRANCH`. Completed approvals remain valid
   under the same policy.
4. Retry the failed operation and verify your work before discarding the backup.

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

Review can display up to 16 MiB of file contents. Both sides of each
change count, with identical contents counted once across the review.
Required changes take priority. If they alone exceed the limit, jailbox
names the largest required change by its combined before and after size.
To review earlier commits first, run `git branch part COMMIT` in the
sandbox with the last commit of a smaller batch, then `jailbox review part`
on the host. Approve that batch and retry the original branch. If a single
change exceeds the limit, make it on the host.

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
other new commits still receive their own checks. Within one host fetch,
check or direct push, the relay compares each commit with each parent once
and decides separately for each branch.

Git can update protected paths in the same sandbox. Jailbox restores
advisory file permissions at every launch. With the default writable root
and no read-only paths, only launch restores write permissions you cleared
by hand. Otherwise, Git 2.54 or newer in the image also reapplies permissions
after common Git operations. That version checks the staged content
before a commit, including when you finish a merge with `git commit`.
The hook allows work that only needs approval so you can commit it for
review. Automatic merge commits and older Git still need the manual check.
A lost relay connection can temporarily block commits while the relay
reconnects. If it stays unavailable, follow the
[relay recovery steps](#use-git-in-the-sandbox).

The relay allows 90 seconds for a check, 16 MiB of Git inspection output
and a 128 MiB upload. If a check hits a limit, use `jailbox review` on the
host to review the committed work.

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

If a fetch or review failed partway through updating sandbox branches,
each stopped fetch warns that branches may be old or missing. This also
applies when Git skipped a branch because its history was cut off.
**`git fetch --prune jailbox` can remove a host tracking branch that is
temporarily missing from the copy.** The sandbox keeps its work. To get
a current copy and clear the warning, run `git fetch jailbox` on the host
with the sandbox running. `jailbox review` still needs a running sandbox.

The review remote is read-only. If Git already has a conflicting remote
name, launch reports it and skips registration. Resolve the conflict, then
stop and relaunch the sandbox. The installer places `git-remote-jailbox`
beside `jailbox`. Launch warns if the helper is missing from `PATH`.
If launch fails, jailbox rolls back its own registration when safe and
leaves existing remotes and tracking refs alone. If cleanup is incomplete,
inspect the reported registration and resolve the error before relaunching.
`jailbox --clean` deletes approvals and removes the review remote and its tracking refs when safe.
`jailbox --uninstall` offers to remove the listed review remotes. Type
`yes` and press Enter to confirm. If displaying the list or prompt or reading
your answer fails, the remotes and tracking refs stay in place. Program
uninstallation proceeds separately.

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
not. The relay does not sign commits.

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
`jailbox --clean` per project before uninstalling. It deletes the home, portal, runtime
state and sandbox clone, including uncommitted work and unpublished commits.

Cleanup waits for the development container to be removed. If removal fails and the container might still exist, fix the Podman error and retry. Uninstall leaves running containers alone. Both commands warn and name the repository if another container can write to it or Git settings such as configured hooks or repository-level includes prevent safe removal. Uninstall still finishes even if Podman is unavailable and the remote must be removed manually. Stop any sandbox with write access, inspect Git settings and hooks in a trusted editor, and remove the remaining remote manually once you trust the checkout.

## Recipes

### Run an AI coding agent with egress control

Run `jailbox init`, then edit `jailbox.conf` in the project root. List the
[outbound hosts](#outbound-hosts) your agent and toolchain need, including
any download destinations they redirect to.

```conf
# Claude Code + npm toolchain (check your agent's docs for its endpoints):
EGRESS_ALLOW=api.anthropic.com,claude.ai,statsig.anthropic.com,sentry.io,registry.npmjs.org,github.com,api.github.com,release-assets.githubusercontent.com
```

Launch with `jailbox`, open the integrated terminal, and run your agent
there. For refused proxy requests, see
[Troubleshooting](#troubleshooting) for how to spot and allow a blocked
host. Without `EGRESS_ALLOW`, the container has unrestricted outbound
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
# Launch inputs receive automatic review protection.
# READONLY_PATHS blocks publication even for names that do not exist yet.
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
`AGENTS.md`, `CLAUDE.md`, and `.github/workflows`
paths, in that order, as comments. Add chosen paths to the single comma-separated
`READONLY_PATHS=` assignment; suggestions do not enable protection themselves.
Configuration uses strict `KEY=value` lines (no shell syntax, values cannot
contain whitespace or ASCII control characters):

Use `jailbox --config PATH`, `jailbox --config PATH --no-editor`,
or `jailbox --config PATH validate` to select a
complete config file. The option must precede the command and is rejected for all other commands. The selected file
replaces rather than merges with the project config. Relative settings still
resolve from the project root. The default `jailbox.conf` is still required when
selecting an external file; it remains an automatic protection anchor.
The selected file is the only file parsed. Both the default and any selected
project-local file receive review protection. Neither grants write access. Launch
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
| `EPHEMERAL_HOME` | `false` | Exact lowercase `true` or `false`. `true` deletes the home on stop. Empty or other values are invalid. |
| `HOME_SETUP_SCRIPT` | — | Executable project-relative script run in a newly created sandbox home |
| `SETUP_INPUT_SCRIPT` | — | Executable project-relative host script whose stdout supplies setup input |
| `GIT_RELAY` | `hold` | `hold` or `direct`; how sandbox Git reaches host remotes. See [Git in the sandbox](#use-git-in-the-sandbox) |
| `GIT_RELAY_ALLOW` | — | Comma-separated pushes `direct` allows: `delete`, `tags` |
| `GIT_RELAY_PROJECT_CONFIG` | `false` | Exact lowercase `true` applies the host repository's own Git connection settings to relayed transfers |
| `EDITOR` | `codium`, then `code` | Editor preference (`codium` or `code`); frontend-only, file-exclusive key |
| `EGRESS_ALLOW` | unset (unrestricted) | Comma-separated [outbound hosts](#outbound-hosts). Names are exact. `*.example.com` includes the bare name and all subdomains. |
| `READONLY_PATHS` | — | Paths the relay blocks from publication, with advisory read-only permissions |
| `REVIEW_REQUIRED_PATHS` | — | Paths editable in the relay clone but requiring host publication |
| `PROTECTION_ANCHORS` | — | Additional automatic review protection without granting write access |
| `WRITABLE_PATHS` | — | Comma-separated project paths allowed to remain writable; non-empty makes the project base read-only |

Resource-limit values are passed to Podman verbatim; Podman validates them
when the development container starts, so an unsupported value fails at
launch with Podman's own diagnostic. The [proxy limits](#outbound-hosts)
are fixed separately.

Annotated example:

```conf
DEV_IMAGE=node:22-bookworm

# Or build from source:
DEV_CONTAINERFILE=./Dockerfile
DEV_TARGET_STAGE=dev

# Optional editor preference. Defaults to codium when available, then code.
EDITOR=codium

EGRESS_ALLOW=github.com,raw.githubusercontent.com,api.github.com,*.example.com

# Block publication of changes to these paths.
READONLY_PATHS=Makefile,.husky,scripts/deploy.sh
REVIEW_REQUIRED_PATHS=.github/workflows
```

Before connecting, jailbox warns if the editor server may be incompatible
with the image’s C library. See [editor requirements](image-compatibility.md#editor-requirements).
Jailbox still tries to open the editor and leaves the sandbox running.

Alpine-based dev images require `EDITOR=codium`: VS Code Remote SSH does not
support Alpine SSH hosts. See the [tested configurations](#tested-configurations)
matrix for the supported editor/OS combinations.

### Outbound hosts

Leave `EGRESS_ALLOW` empty for unrestricted outbound access. Otherwise,
list hostnames without URLs or ports. Use at least two dot-separated labels
of 1–63 letters (ASCII), digits or interior hyphens, up to 253 characters
in total. Use DNS names only. Numeric addresses, including abbreviated and
hexadecimal forms, are rejected. Matching ignores case.

- `github.com` allows only that name. Add `api.github.com` separately if needed.
- `*.github.com` includes `github.com` and every level below it. Only a single
  leading `*.` is valid. Use it only if you trust every subdomain.

Filtered SSH sessions supply the proxy through environment variables.
Jailbox leaves `~/.curlrc` and `~/.wgetrc` alone. If you start `curl` or
`wget` without the session's variables, it cannot find the proxy unless
you configure it yourself.

The proxy allows plain HTTP on port 80 and HTTPS tunnels on port 443.
Use `http://host/path` without an explicit `:80`. See
[network enforcement](security.md#network-enforcement) for the limits.

The proxy serves 64 connections at once, with 128 MiB of memory, no extra
swap, 2 CPUs and 256 processes including threads. Additional connections
may wait or fail. If a readiness check fails during busy downloads, retry
after some connections close.

If the proxy stops, even after running out of memory, the development
container keeps running and your files stay intact. Outbound requests fail.
`shell`, `exec` and `jailcore connection-info` report the stopped proxy.
Repeat your original launch with the same settings to restart it. If jailbox
reports incompatible proxy limits, save anything you need from an ephemeral
home, run `jailbox stop` and repeat the launch.

With filtering enabled, `jailbox` adds the selected editor's server download
hosts. All programs in that sandbox can use them.

- VS Code (`code`) adds `update.code.visualstudio.com`, `vscode.download.prss.microsoft.com` and `main.vscode-cdn.net`.
- VSCodium (`codium`) adds `github.com` and `release-assets.githubusercontent.com`.

Check the launch summary for the full list. To see it again, repeat the same
launch command with the same configuration. `jailbox --no-editor` and
`jailcore up` add no hosts. To change the list, save any work in an ephemeral
home, run `jailbox stop` and launch again.

### Attach from a terminal

After either kind of launch, run `jailbox shell` or `jailbox exec -- pwd`. Repeat the file selection when using a custom configuration, for example `jailbox --config team.conf shell`. Jailbox reads the file again and includes the last validated editor’s download hosts only when filtering is enabled. It remembers the launch mode even if opening the editor failed. A successful human stop, reset or full cleanup forgets the mode. If attachment fails, check the file selection and any policy changes before stopping and repeating the original launch.

### Editor preferences

Each project has an isolated host profile shared by VS Code and VSCodium. In its `User/settings.json`, jailbox maintains `remote.SSH.configFile` and keeps `remote.SSH.enableAgentForwarding` false. SSH independently disables agent forwarding. New profiles start with `remote.autoForwardPorts` false and `files.readonlyFromPermissions` true. You can edit or delete either default. Reopening preserves your other settings, comments and trailing commas. Save or repair conflicting or invalid JSON before trying again.

Filtered sessions supply proxy variables over SSH. Your own `http.proxy` can override them and break downloads. To clear a stale value from an older profile, open **Preferences: Open User Settings (JSON)** in the jailbox window, remove the `http.proxy` entry and reopen the window. Jailbox leaves the setting alone when filtering changes. Network enforcement stays in the sandbox and proxy.

## How It Works

jailbox follows a clean layered approach:

1. **Dev Image** — Uses or builds from your existing `Containerfile`/`Dockerfile`
2. **Wrapper Image** — Adds OpenSSH server, creates the managed `jailbox` user, and installs hardened sshd config
3. **Runtime** — An independent Git clone, mounted at `/home/jailbox/project` with the configured path protections, plus a home volume governed by the recorded retention policy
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
- A generated SSH config is needed for dynamic ports and host key pinning
- jailbox uses per-project editor profiles to avoid mutating your normal VS Code settings

**What jailbox avoids**:
- Mutating host `~/.ssh/config`
- Mounting runtime sockets
- Overwriting `.vscode/settings.json`

### Project image requirements

Use a development stage with a shell, a supported package manager and shared tools accessible to the managed user. See [Designing a development image for jailbox](image-compatibility.md) for requirements, inherited settings and writable cache examples.

## Troubleshooting

A fresh launch reuses the project's last SSH port when it is free and the
saved record is usable. Jailbox warns and ignores an invalid record,
including one readable by other users. If the port is in use, jailbox
picks a free one and prints both numbers. The SSH
alias and configuration file path stay the same, so editor connections
follow the change. A stopped container keeps its port when it resumes.
The saved port survives `jailbox stop` and `jailbox reset`. `jailbox --clean` removes it.

Follow the failing command’s diagnostic. Choose the check that fits your question.

- Check file settings and local inputs with `jailbox --config jailbox.conf validate`. Substitute your selected file if needed.
- Check environment settings and local inputs with `jailcore validate`.
- List resource state with `jailbox status`. It reports `absent` after a successful `reset` or `--clean`. If you had a sandbox Git clone, `reset` keeps it and `--clean` deletes it.
- Get manual SSH instructions with `jailcore ssh-config`.

None of these proves attachment readiness. Machine callers can check it with
[`jailcore connection-info`](automation.md#connection-metadata-and-local-validation).
It needs environment settings
matching the launch policy, including added protections and editor hosts.
Check these before stopping anything. To relaunch, repeat your original
command with the intended settings, including any `--config` selection.

| Symptom | Cause / fix |
|---|---|
| Tools disappear or their first download fails | Check the [image search path and cache locations](image-compatibility.md#toolchain-workflows). Stop and relaunch after rebuilding. |
| Git ignores saved settings or cannot write them | Check [image Git variables and retained settings](image-compatibility.md#git-and-retained-settings). |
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
| A request or editor download fails in egress mode | Find the proxy with `podman ps` and check `podman logs <project>-proxy` privately. Logs can include URLs with secrets. For `Proxying refused on filtered url` or `Could not connect to upstream proxy` (HTTP 502), check the [host and port](#outbound-hosts), including redirect destinations. Add only trusted missing hosts, then stop and relaunch. |
| VS Code cannot connect to an Alpine-based container | VS Code Remote SSH does not support Alpine hosts; set `EDITOR=codium` |
| Editor preflight reports missing binary or Remote SSH extension | Install the named requirement; select `EDITOR=codium` or `EDITOR=code` in `jailbox.conf` |
| Git changes made on the host are absent in the sandbox | Jailbox uses an independent clone. The first launch copies only committed work; later updates arrive through your configured Git remotes. See [Git in the sandbox](#use-git-in-the-sandbox). |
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
We do not yet have a dedicated Apple Silicon runtime CI host.

No verified Apple Silicon runtime result is recorded here. VM startup, shared
file ownership and clone isolation, SSH forwarding, egress filtering, home
retention, and actual editor attachment on macOS remain unverified. Passing
portable tests or Linux runtime tests does not establish those Mac behaviors.
Closing this gap requires a Mac host that can run Podman Machine, with recorded
test results for the relevant macOS, architecture, Podman, image, and editor versions.

<!-- BEGIN GENERATED: tested-matrix -->
<!-- Generated by scripts/gen_tested_matrix.py from versions.env. Edit those, then run: python3 scripts/gen_tested_matrix.py --write -->

The test gates install the exact versions pinned in
[`versions.env`](https://github.com/francoisnt/jailbox/blob/master/versions.env) — editors, Remote SSH extensions, the
VSCodium REH server, and container base images — so a green gate vouches for
this specific matrix. A daily workflow tests the newest published release with
the newest editors and records the result in the release history linked below.

| Container OS | VS Code 1.151.1 | VSCodium 1.143.17232 |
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
commit, and development image tags. A `release` row also lists the
Podman version observed by the Linux runtime gate. An `editor-check` row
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
