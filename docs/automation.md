# Automation guide

[Home](../README.md) · [Development](development.md) · [Automation](automation.md) · [Security](security.md)

Use `jailcore` to manage development sandboxes from scripts or an orchestrator. It ships with the human command `jailbox` and works independently with the bundled runtime files. The installer uses Bash 3.2 or newer.

**Save work before cleanup.** The human commands `jailbox reset` and `jailbox --clean` ask for confirmation and clear remembered host permissions after success. Unattended `jailcore reset` deletes the home. **`jailcore --clean` deletes the home, portal and sandbox clone, including unpublished work, without prompting.** Machine cleanup leaves frontend permissions and launch mode untouched.

Core reads `JAILBOX_CONFIG_*` environment variables and never loads
`jailbox.conf`. It owns sandbox creation, validation, attachment, and cleanup.
Read the shared [security model](security.md) before choosing access policy.

- [First sandbox](#first-sandbox)
- [Environment configuration](#environment-configuration-jailbox_config_)
- [Command reference](#command-reference)
- [Connection metadata and local validation](#connection-metadata-and-local-validation)
- [Machine discovery and inventory](#machine-discovery-and-inventory)
- [Lifecycle](#lifecycle)
- [Configuration and version compatibility](#configuration-and-version-compatibility)
- [Versions and releases](#versions-and-releases)

## First sandbox

Follow the [installation instructions](../README.md#quick-start) and
[host requirements](development.md#requirements). Core needs no editor or Remote
SSH extension. Choose a [compatible development image](development.md#project-image-requirements).

In a Bash terminal, from the top level of the Git checkout:

```bash
export JAILBOX_CONFIG_DEV_IMAGE=node:22-bookworm
jailcore validate
jailcore up
jailcore status
jailcore exec -- pwd
jailcore stop
```

Stop if any command fails. After a successful launch, status prints `running`,
and the example command prints `/home/jailbox/project`. Stop removes containers
and networks while retaining the default persistent home and the independent clone.
See
[Git in the sandbox](development.md#use-git-in-the-sandbox). This example permits
project writes and unrestricted outbound access; configure path and network
restrictions before launch as needed.

Keep the same effective environment policy for `up`, `exec`, `shell`, and
`connection-info`. In scripts, check every exit status and stop dependent work
on failure. A command that fails because of SIGHUP, SIGINT or SIGTERM exits with
128 plus the signal number, so Ctrl-C gives 130. If the command had already
failed, it keeps the original status. For `exec` and `shell`, SSH sets the
status once it starts. Serialize lifecycle operations for each project, including launch
and subsequent connection inspection. For an interactive login shell, run
`jailcore shell` before stopping, from a terminal.

Run `jailcore portal` to get the absolute host path shared with `/portal`.
It prints one newline-terminated path without opening a file manager.
It works while stopped and needs no Podman or configuration. Exit status 3
means there is no portal directory. Launch first. Check for success before
using the path. [Files bypass Git review](security.md#important-realities).

If saved state belongs to another directory or lacks its identity record,
`up`, `shell`, `exec` and `connection-info` refuse reuse. Core never prompts.
Restore the original checkout or run [jailbox in a terminal](development.md#replacing-a-checkout).
Host review and Git transfers require a successful launch after confirmation.
An unreadable or malformed record must be repaired. Inventory and cleanup
remain available. `reset` retains the record and clone. `jailcore --clean`
deletes both, including unpublished work.

`project-check` is for the bundled frontend to check the directory before
asking for host permissions and record a terminal decision. Scripts should
stop on refusal and leave that decision to the developer.

For editor or SSH integrations, use `connection-info` to obtain validated
connection records. Its binary output and parsing contract are described below.

Machine commands consume only declared `JAILBOX_CONFIG_*` environment variables.
The `jailbox` frontend owns `jailbox.conf`. Launch, `validate`, `shell` and `exec`
parse the default file or the file selected with `--config PATH` and pass composed policy to
machine commands as child processes. These file workflows replace inherited
`JAILBOX_CONFIG_*` entries, reporting ignored variable names on stderr without
printing values. Unrelated environment entries remain available to children.
Use `jailcore up` for machine launches with the intended environment settings.

## Environment configuration (`JAILBOX_CONFIG_*`)

Every configuration key has exactly one derived spelling:

```bash
JAILBOX_CONFIG_DEV_IMAGE=node:22-bookworm \
JAILBOX_CONFIG_EGRESS_ALLOW_0=github.com \
JAILBOX_CONFIG_EGRESS_ALLOW_1=api.github.com \
JAILBOX_CONFIG_READONLY_PATHS= \
JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS= \
JAILBOX_CONFIG_PROTECTION_ANCHORS= \
jailcore up
```

For `jailcore up`, the indexed `EGRESS_ALLOW` values are the full list.
Core adds no editor hosts. Keep the same entries for attachment. See
[outbound hosts](development.md#outbound-hosts) for exact names, the
`*.example.com` form and port limits.

- Scalars: `KEY` becomes `JAILBOX_CONFIG_KEY`. An absent variable receives
  the key's default; a present empty variable is an empty value.
- Arrays: contiguous members `JAILBOX_CONFIG_KEY_0`, `JAILBOX_CONFIG_KEY_1`,
  … starting at zero, each non-empty; a bare empty `JAILBOX_CONFIG_KEY=`
  declares an explicitly empty array. Indices are `0` or a nonzero decimal
  without leading zeros; gaps, `_01`-style suffixes, mixing the bare form
  with indexed members, and non-empty bare variables are rejected before
  anything is mutated, naming the offending variable.
- Values are ordinary bytes including commas and spaces; any ASCII control
  character (including newline) is rejected. jailbox imposes no member-count
  maximum — total environment/argument size and host runtime capacity are the
  operational ceilings.
- Unknown `JAILBOX_CONFIG_*` names are rejected. File `EDITOR`
  selects the editor for bare launch.

`jailcore up` never reads `jailbox.conf`, even when no environment keys are set.
`up`, `exec`, `shell`, `connection-info`, and `validate` consume environment
configuration. Bare launch and `--no-editor` consume file configuration.
`stop`, `reset`, `portal`, `status`, `config-schema`, `ssh-config`, `init`,
`--clean`, `--version`, `--help`, and `--uninstall` never read it.

The [configuration key table](development.md#file-configuration-jailboxconf)
lists defaults and meanings shared with file configuration; `EDITOR` is
frontend-only. Machine arrays use the indexed syntax above, not comma-separated
file syntax. Core automatically protects the selected in-project Containerfile
and both selected setup scripts. The frontend adds config-file protection and
editor bootstrap hosts.

For example, `REVIEW_REQUIRED_PATHS=ci,deploy` in `jailbox.conf` corresponds to
`JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=ci` and
`JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_1=deploy`. A single indexed value
`JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=ci,deploy` names one path containing a
comma. A directory covers its descendants. A `*` names a literal asterisk.

Set `JAILBOX_CONFIG_HOME_SETUP_SCRIPT` to initialize a newly created home and
`JAILBOX_CONFIG_SETUP_INPUT_SCRIPT` to supply its stdin. The input script
requires a home setup script and runs on the host with the invoking user's
permissions. Both scripts run only for a new home.
`JAILBOX_CONFIG_EPHEMERAL_HOME` defaults to `false`.
Set it to `true` to delete the new home on stop. An empty value is invalid.
See the
[script contract and examples](development.md#reproducible-home-setup).

A trusted machine caller authorizes the supplied host capabilities by
invoking `up`. Core never asks for consent or consults frontend grants.
Review the setup pair, Git settings and publication
destinations before launching. Core checks the selected inputs and limits
later transfers to the launch scope. Machine cleanup leaves frontend
permissions untouched.

Git relay settings use `JAILBOX_CONFIG_GIT_RELAY`,
`JAILBOX_CONFIG_GIT_RELAY_ALLOW_0`… and `JAILBOX_CONFIG_GIT_RELAY_PROJECT_CONFIG`.
Use host Git 2.34 or newer at the top level of a checkout. A new clone
requires a commit on the current branch. For a new project, run `git init`,
review the intended files and make the first commit yourself.
Both modes allow fetches from host remotes. The default `hold` refuses
pushes to those remotes and `direct` allows publication.
`up` creates the sandbox clone on first
launch from committed host work and registers the host review remote;
`stop` and `reset` keep the clone and `--clean` deletes it and removes the remote. A stopped
relay container can resume with `up` after retiring and draining its old
relay service.

With `JAILBOX_CONFIG_GIT_RELAY=direct` or `JAILBOX_CONFIG_GIT_RELAY_PROJECT_CONFIG=true`,
`up` refuses to reuse or resume a relay container if host remotes or replayed
Git connection settings differ from those at launch. To use the changes,
run `jailcore stop` followed by a fresh launch.

While the original container is running, the Git relay reconnects automatically.
Attachment to a relay sandbox fails until the live check passes. If the
connection does not recover, use `stop` and repeat the original launch.
Stop deletes ephemeral homes and keeps persistent ones. Use `up` only with
the matching machine environment. See
[Git in the sandbox](development.md#use-git-in-the-sandbox).

## Command reference

This is the complete CLI reference. Bare launch, `--no-editor`, `--config`,
and `init` belong to the [development workflow](development.md).

<!-- BEGIN GENERATED: public-api -->
<!-- Generated by python3 scripts/lib/public_api.py --write -->
```bash
jailbox --config PATH # Load configuration from PATH instead of project jailbox.conf
jailbox init          # Create jailbox.conf and a starter Containerfile if no build file is found
jailbox --no-editor   # Launch from the config file without opening an editor
jailbox validate      # Check configuration and local launch inputs
jailbox status        # Print this project's resource inventory state
jailbox portal        # Print and open the host folder shared with /portal
jailbox shell         # Open an interactive login shell in a running sandbox
jailbox exec          # Run a command: exec [--] CMD [ARG...]
jailbox review        # Inspect, approve and integrate sandbox commits: review [BRANCH]
jailbox stop          # Stop and remove this project's jailbox containers, networks, and ephemeral home
jailbox reset         # Save needed home files first. Stop and permanently delete all home contents, keeping the sandbox Git clone and portal
jailbox --clean       # Save work first. Permanently delete containers, networks, home, portal, runtime state, derived images and the sandbox Git clone, including uncommitted work and unpublished commits
jailbox --uninstall   # Remove this jailbox installation from the host
jailbox --version     # Show the build version without reading configuration
jailbox --help        # Show this help
jailcore up            # Launch the sandbox using environment configuration
jailcore stop          # Stop and remove this project's jailbox containers, networks, and ephemeral home
jailcore reset         # Save needed home files first. Stop and permanently delete all home contents, keeping the sandbox Git clone and portal
jailcore --clean       # Save work first. Permanently delete containers, networks, home, portal, runtime state, derived images and the sandbox Git clone, including uncommitted work and unpublished commits
jailcore portal        # Print the host path of the shared /portal folder
jailcore exec          # Run a command: exec [--] CMD [ARG...]
jailcore shell         # Open an interactive login shell in a running sandbox
jailcore project-check # Check the project directory for jailbox
jailcore review-prepare # Prepare checked sandbox commits: review-prepare [BRANCH]
jailcore review-apply  # Record approval: review-apply BRANCH CANDIDATE TOKEN
jailcore config-schema # Print machine configuration key names and types
jailcore status        # Print this project's resource inventory state
jailcore connection-info # Print validated NUL-delimited connection and workspace metadata
jailcore validate      # Check configuration and local launch inputs
jailcore ssh-config    # Print manual SSH config instructions for this project
jailcore --version     # Show the build version without reading configuration
jailcore --help        # Show this help
```
<!-- END GENERATED: public-api -->

## Connection metadata and local validation

`jailcore exec [--] CMD [ARG...]` runs a non-interactive command in a healthy,
already-running sandbox using only `JAILBOX_CONFIG_*` environment policy.
It uses the same complete attachment checks as `connection-info`, and never
creates, starts, repairs, or replaces resources. Arguments after `exec` (and
its optional leading `--`) are passed literally, including empty arguments.
Jailbox reserves binary stdin for the command and never reads it during
validation.
The installed exec helper starts the command in `/home/jailbox/project`.
No login shell is added: request one explicitly with
`jailcore exec -- bash -lc 'your command'` when needed. The [SSH session environment](image-compatibility.md#session-environment) includes image defaults. Filtering sets the proxy environment variables.

SSH starts a noninteractive shell that may read `~/.bashrc` in the sandbox.
The exec helper does not source it again. If a startup file reads stdin, it can consume data meant for your command.
Anything it prints to stdout can corrupt the command's output. Run prompts
and banners only in interactive shells. If you run a script, its interpreter
can also load startup files.

The Base64 argument frame is limited to 49,152 bytes; larger frames fail with
`argument list too long for jailbox exec`. SSH uses pinned host keys and no
PTY. The remote exit status is returned, with 255 ambiguous between a remote
exit and SSH failure. Ctrl-C ends local SSH promptly, but neither Ctrl-C nor
closing SSH guarantees signal delivery or termination of an unconfirmed remote
process. Coordinate lifecycle mutations separately from attachments.
Digest mismatch diagnostics list only recognized current invocation key names
in declaration order (or explicitly say none are present), never values.
Those names provide current-side context and cannot identify which launch-side
input differed; matching effective policy is required, regardless of provenance.

`jailcore shell` opens an interactive login Bash in an already-running compatible
sandbox. It requires terminals on both stdin and stdout, accepts no arguments
or `--config`, and uses only `JAILBOX_CONFIG_*` environment policy. Use the same
effective policy as launch, including any editor-added policy. It performs the
same attachment validation and digest diagnostics as `exec`; it never prompts
to launch or repair resources. If the sandbox is absent, repeat your original
launch, including any `--config` selection. Use `jailcore up` only with the
matching machine environment. Other refusals explain the required recovery.

The shell starts in `/home/jailbox/project` with the SSH session environment,
including any proxy settings, before sandbox-local login startup files
run. A failed directory change aborts attachment. Startup files may customize
PATH, the working directory, and proxy variables; jailbox does not reset those
customizations afterward or load the host's login profiles. You can also use
your editor's terminal or use `jailbox [--config PATH] shell` for a file-based session.

SSH allocates a remote PTY: terminal Ctrl-C interrupts the foreground remote
command, resizing propagates, and normal exit or disconnect restores the local
terminal. Signals sent directly to the local client retain ordinary SSH
behavior. The remote exit status is returned; 255 can also mean SSH failure.
Disconnecting does not guarantee termination of every remote process. Coordinate
lifecycle mutations separately from shell attachment, as with `exec`.

`jailcore connection-info` consumes only `JAILBOX_CONFIG_*` environment
configuration, including defaults when none is set. It validates the current
digest, every surviving policy-bearing resource, SSH generation, runtime
hardening, clone, portal and runtime mounts, socket isolation, and live SSH and proxy
health without repairing or starting anything. Missing or stopped compatible
sandboxes need `up`. Incompatible state
needs the recovery reported by the command, with recorded home retention or
deletion explained.

Success emits these seven required records in order, each terminated by NUL,
with a literal TAB separating its name and verbatim value:

| Name | Value |
|---|---|
| `ssh_config` | Absolute validated generated client-config path |
| `ssh_host` | Exact generated host alias |
| `remote_path` | Absolute sandbox project path, currently `/home/jailbox/project` |
| `project_id` | First 12 lowercase hexadecimal SHA-256 characters of the canonical host project path |
| `proxy_url` | Live internal `http://<IPv4-address>:8888`, or empty without filtering |
| `git_relay` | `hold` or `direct` |
| `ephemeral_home` | Validated home retention, `true` if stop deletes it or `false` if stop keeps it |

`proxy_url` describes only the jailbox proxy. Without filtering it stays empty even when programs use an image-defined proxy.

The release version governs the schema. Consumers must require exit success,
split each NUL-delimited record on its first TAB, check names against
`[a-z][a-z0-9_]*`, reject duplicates, missing/out-of-order required fields,
invalid required values, and an unterminated final record. Unknown valid fields
may follow the required fields; their values are opaque. Values preserve all
accepted bytes, but framing does not widen configuration or SSH path syntax.
Use `IFS= read -r -d ''` or save stdout to a file: shell command substitution
cannot preserve NUL bytes. Failure emits diagnostics on stderr and no records.
Callers must serialize lifecycle changes per project and exclude them throughout
dependent inspection/attachment sequences, including the complete `up` then
`connection-info` interval. All callers, including other terminals and automation,
must cooperate: jailbox provides neither a lock nor an atomic multi-command
transaction. Successful attachment does not protect a long-lived session from
later lifecycle changes.

Only `jailcore up`, `exec` and `shell` enforce the Podman 4.9.3 minimum.
They fail before sandbox inspection or changes if the engine is too old or
its version cannot be read. The server version counts for remote engines.
Other commands remain available for inspection, validation, review and cleanup.
`connection-info` still checks readiness before printing connection instructions.
It opens no user session. Only the editor frontend checks the image’s C library.

`jailcore validate` also consumes only environment configuration, ignoring even
a malformed `jailbox.conf`. It checks defaults, declarations, local paths and
protected launch inputs. Without `DEV_IMAGE`, a Containerfile and accessible
build context are required. Success certifies only configuration and local
inputs, not image contents, build success, port availability, editor readiness,
or sandbox health. It requires no Podman, SSH, editor, or project identity hash
and writes no state. `jailbox --config PATH validate` explicitly validates file
policy using headless composition; `connection-info` rejects `--config`.

`jailcore ssh-config` ignores configuration and needs neither Podman nor SSH.
It reports the identity-derived path and alias and a safely quoted SSH
`Include` instruction where representable. An inspection error reports
`unknown` for existence. Only confirmed absence reports `no`. For validated
connection data use `connection-info`. For editors, the
`remote.SSH.configFile` setting can point at the generated config.

## Machine discovery and inventory

`jailcore config-schema` prints one newline-terminated record per machine key:
the uppercase key name (`[A-Z][A-Z0-9_]*`), one literal TAB, then `scalar` or
`array`. Scalars appear in declaration order, followed by arrays in declaration
order; new keys are appended to their respective declaration arrays. Frontend
keys such as `EDITOR` are excluded. There are no headings, defaults, values,
colors, or diagnostics on stdout. Discovery needs no project configuration,
Podman, SSH, hash utility, or editor.

The jailbox release version governs this schema. Consumers should select a
compatible release range using `jailcore --version`, accept additional valid
keys within that range, and reject malformed records, duplicate keys, invalid
names, unknown types, and missing keys they require. Failed declaration
validation exits nonzero with diagnostics on stderr and empty stdout.

`jailcore status` uses the canonical physical current directory to identify the
project. On success it exits zero and prints exactly one word plus newline:

- `running`: the development container is running, regardless of support
  resource health or SSH damage.
- `stopped`: the development container is not running and at least one derived
  development/proxy container, plain/internal/external project network, or home
  volume exists.
- `absent`: none of those resources exists.

Images and host SSH/runtime state do not affect this inventory. A persistent,
legacy unlabeled, or corrupt-label home retained by `stop` yields `stopped`;
removing an ephemeral home with the other resources yields `absent`, as does
successful `reset` or `--clean`. Status uses Podman to
identify project resources. It needs no configuration, configuration digest, SSH or editor. It does not repair
or mutate state, and it does not certify readiness to attach.

Failed identity derivation or required engine inspection exits nonzero, leaves
stdout empty, and reports the error on stderr. Consumers must check both the
exit status and exact output. Neither discovery command emits configuration
values or SSH material. Initialization is local and needs no inventory check.

## Lifecycle

`up` ensures the declared sandbox is ready. It creates an absent sandbox,
resumes compatible stopped containers, and reuses healthy running containers
without restarting them or rotating SSH credentials. Eligible partial states
are completed in dependency order: for example, a missing proxy can be created
on valid surviving networks. Missing networks beneath a surviving container,
damaged SSH material, changed policy, and unhealthy running
components refuse reuse without repair. Check the effective launch policy
before replacing anything. Stop deletes ephemeral homes and keeps persistent
ones. Repeat the original launch with any `--config` selection. This example
assumes a machine launch with the matching environment.

```bash
jailcore stop
jailcore up
```

Bare `jailbox` launches the sandbox from `jailbox.conf` and opens the configured
editor. `jailbox --no-editor` uses the same file workflow without editor discovery,
bootstrap hosts, or editor launch. `jailcore up` launches using only
`JAILBOX_CONFIG_*` environment configuration. Both file launches check host permissions, compose one environment and invoke
public `up` and then `connection-info` child processes, just as an external
orchestrator would. Only after both succeed can the frontend show its summary and open a requested editor. No
launch automatically replaces an incompatible sandbox.

Concurrent launches, stops, resets, or cleans for one project are unsupported. The
frontend does not lock the interval from `up` through `connection-info` and
editor launch; coordinate other terminals and automation throughout that
sequence. Once connected, the editor session has no lifecycle protection:
another caller's `stop`, `reset` or `--clean` disconnects it.

Before changing sandbox state, launch validates the complete resource inventory,
stored home policy, SSH generation, mounts, hardening, network attachments, and
independently observable running health. Readiness that depends on an eligible
missing or stopped component is checked after creation/start. Required checks
fail closed. External website
availability is advisory; failed DNS or transport is never proof of isolation
or proxy denial. Attachment checks retain the required local security checks
but do not probe the availability of allowed websites.

`stop` removes the development and proxy containers and all three project
networks. A home created with effective `EPHEMERAL_HOME=true` is removed
after its container. Before stopping, use `jailcore exec` with the launch
environment to [save needed files](development.md#reproducible-home-setup).
Images and unrelated project runtime
files are preserved, including the sandbox clone, the last branch snapshot
and review approvals. SSH-generation material is removed after the development
container. The next launch creates fresh containers and rotates both client
and server key pairs. Stop is idempotent, succeeds when either or both containers
are already gone, and never reads or creates configuration, so it stays usable
when `jailbox.conf` is missing or malformed.

To replace the home, **save needed home files first**, then run `jailcore reset`.
It performs the same teardown as `stop` and permanently deletes the home
regardless of retention, along with its setup completion record.
It keeps the sandbox Git clone with uncommitted
edits and unpublished commits, relay state, Git approvals, host review remote,
stored SSH port, derived images and frontend grants. It runs without prompting
and does not launch. The next launch creates a home with the requested
retention and runs any configured setup.

If the image build fails after `jailcore stop`, the previous sandbox is already
gone. Fix the build and repeat the original launch. For later failures, follow
the reported recovery instructions.

Save your work first. `--clean` is the full teardown: containers, the home volume, all three
project networks, the portal, the project's runtime state, and the exact derived dev,
wrapper, and proxy image names. It also deletes the sandbox clone with any
unpublished commits and uncommitted work, and removes the owned host review remote and its tracking refs when safe. Cleanup confirms container removal or absence before invoking host Git. If that fails, the registration survives for retry. Uninstall leaves sandboxes running. Even with confirmation it skips unsafe removals. Both commands warn and leave the remote in place if a running container can write to the checkout or shared Git directory, Podman inspection fails, or Git settings prevent safe removal. An external `DEV_IMAGE` is untouched unless
deliberately named as one of those three derived images.

All three commands act on the project's exact derived Podman names and on no others —
the two containers, three networks, and home (subject to stored retention for
`stop`), plus the three derived images for `--clean`. They never read
configuration and never compute the configuration digest, so they stay usable
when `jailbox.conf` is missing or malformed; whatever occupies one of those
names is removed, regardless of what created it. The names include a hash of
the project's physical path, so an unrelated occupant is improbable. Every target is probed before
anything is deleted. Both `stop` and `reset` also read home metadata first.
A probe or required metadata inspection failure aborts without deletion. A later removal failure
reports an error and leaves a partially completed cleanup that can be retried.

New homes record `jailbox.ephemeral-home=true|false` at creation. Stop follows
that stored value, independently of current configuration. Unlabeled legacy
homes remain unlabeled and persistent. A present invalid label (including an
empty value) makes stop warn and preserve the home. Launch refuses to reuse it.
A metadata inspection error never counts as a legacy or corrupt label.
Home refusals take precedence over configuration digest mismatches. Jailbox
never replaces an existing home automatically.

Keep `JAILBOX_CONFIG_EPHEMERAL_HOME=false` to reuse a healthy persistent or
legacy home and skip new-home setup. For a corrupt label or a switch from
persistent to ephemeral, save needed home files first and use `reset`. It
deletes the home and preserves the sandbox clone. Use `stop` to change an
ephemeral home to persistent or if the development container is gone but
its ephemeral home remains. Stop deletes the recorded ephemeral home. Repeat the original launch with the intended settings,
including any `--config` selection. For machine launches, supply the matching
environment to `jailcore up`, including the desired retention and setup scripts.

The home setup script is staged at a read-only runtime location in both
relay modes and runs with the project root as its working directory.
Resolve project dependencies from that directory because the staged script
lives outside the project.

Core runs setup after sandbox readiness checks and before `up` succeeds. A
failed provider or setup command makes `up` fail. Normal launch and attachment
refuse a surviving home whose required setup completion cannot be verified.
Fix the setup problem. If the home was removed, relaunch, using `stop` first
only if remaining resources require it. For an incomplete ephemeral home,
`stop` deletes it. For an incomplete persistent home, save needed home files
first and use `reset`, which deletes the home and keeps the sandbox clone.
Repeat the launch as above. Status and recovery remain available with broken
or missing setup inputs.

**State**: host state lives under `${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/`.
Each private shared folder lives separately under `portals/<container-name>/`.
The portal survives `stop` and `reset` with either home policy. `--clean`
deletes it even if replaced. Links are removed without following them.
A nonempty portal counts as saved state for the project directory check.
Core runtime state, including SSH keys/config, is under `projects/<project-id>/`;
`--clean` removes that directory, and both `stop` and `reset` remove SSH credentials while
retaining the saved SSH port and unrelated runtime files. Frontend profiles live separately under
`editor-profiles/<project-id>/` and remain after all three commands. `init` writes
a new default `jailbox.conf` and adds a starter `Containerfile` when neither the
project root nor `.devcontainer` contains a Containerfile or Dockerfile.

Each development-container object owns one SSH generation, prepared on the host
before creation. Its client private key, pinned server identity, and client
configuration stay host-only under the project's `ssh-generation/` directory.
Attachment validates the SSH files against the running container's IPv4
loopback publication. A fresh launch can change the port while keeping the
same alias and configuration path. [SSH port recovery](development.md#troubleshooting)

Server keys, authorized keys and any staged home setup script enter the
container through a read-only mount. Jailbox passes the proxy address through the container environment;
startup validates it and configures SSH to supply session proxy variables even
when an editor's SSH client does not forward them. Reuse validates the container's
proxy address against the current policy. The keep-id user mapping preserves
strict ownership; the authorized-keys path and its parents are not group- or
other-writable. Mutable daemon state
lives separately on a private, managed-user-owned `/run` tmpfs. Startup validates
authentication material and never repairs it or generates replacement keys.

Restarting the same container retains its identities. Orphaned complete or
partial SSH material blocks new creation: use `stop` then repeat the original launch. Compatibility
refusal preserves existing sandbox resources and generation files. Failure
after an allowed start is different: a surviving container is never
automatically stopped or deleted, even if this invocation started it. It may
remain running or have exited; process state, tmpfs, and startup home writes
are not restored.

Handled failures remove only invocation-created resources that survivors no
longer need, removing containers before their credentials. A new proxy needed
by a surviving development container is retained, as is authentication material
when container removal fails. Diagnostics report retained objects, observed
states, cleanup failures, and explicit recovery. Forced termination may leave
partial state for the same inspection and recovery rules. Stop retains or
deletes the home according to its recorded policy.

## Host review

From the host project directory, call `jailcore review-prepare [BRANCH]` to
refresh the relay copies of host remotes and check a committed sandbox branch.
Refresh can run repository-configured Git programs authorized at relay
launch, including a machine launch. It uses no separate frontend permission.
Changed connection settings outside that scope stop the transfer.
Omit `BRANCH` to use the sandbox's checked-out branch. The sandbox must be
running. Preparation leaves both working trees and staging
areas in place. Success writes one newline-terminated UTF-8 JSON object to
stdout. Diagnostics, including fallback to a cached remote, go to stderr.

| Field | Meaning |
| --- | --- |
| `branch` | Name of the sandbox branch reviewed. |
| `candidate` | Full commit ID of the candidate shown for approval. |
| `remote` | Name of the project's usable review remote. The empty string means approval can be recorded but the branch cannot be fetched until the remote is restored. |
| `token` | Opaque token for the candidate, the shown comparisons and the path policy. Pass it back unchanged. |
| `commits` | New commits outside trusted history whose selected comparisons are still unapproved. Predecessors precede descendants. Each has `id`, `parent` (empty for a root) and `changes` for the selected comparison. |
| `files` | Every path touched in the shown comparisons, as objects with `path` and `status` equal to `touched`. |
| `launch_inputs` | Boolean indicating that the shown changes touch configuration or another protection anchor. |
| `blobs` | Included file contents, keyed by blob ID. |
| `omitted_blobs` | Byte sizes of omitted ordinary file contents, keyed by blob ID. |

Each entry in `changes` has `path`, `status`, `review_required` (boolean),
`before` and `after`. Each side has a Git `mode` and an object `id`. An
absent side has mode `000000` and an all-zero ID. A gitlink has mode
`160000` and a commit ID. Other IDs refer to entries in either `blobs` or
`omitted_blobs`. The `branch`, `remote`, paths and included blob contents use
base64 to preserve arbitrary bytes. Treat all candidate filenames and
contents as data. Allow additional JSON fields.

Preparation includes every review-required blob within a 16 MiB total
content budget. It refuses if those blobs alone exceed the budget. Ordinary
blobs use the remaining space. Omitting a blob leaves the paths, object IDs
and change statuses in the response. Join `omitted_blobs` to the `before` and
`after` IDs in `commits` to identify affected paths and byte sizes.
Describe these omissions in the prompt and viewer. Explain that approval
allows the shown review-required changes through host fetches, explicit
checks and direct pushes. Changes to launch inputs take effect after the
user merges them into the host checkout and relaunches.

If no change has `review_required=true`, skip approval. Otherwise, after explicit host approval, call `jailcore review-apply BRANCH CANDIDATE TOKEN`
with the decoded branch name and the exact candidate and token from
preparation. The sandbox can stop before application. The approval itself
leaves host Git state in place. A later preparation expires pending reviews
older than seven days. Recovery of damaged retention storage can discard
pending reviews. Completed approval records persist until project cleanup,
including across cache recovery.

The command writes one newline-terminated JSON object with string fields
`result` and `message` for a recorded approval or a recognized refusal.
Diagnostics, including notice that the sandbox branch has moved, go to stderr.

| Result | Exit status | Caller action |
| --- | --- | --- |
| `applied` | 0 | The approval is recorded. Retrying the same request returns this result even after the pending review expires. |
| `review-again` | 1 | Prepare a fresh review. The candidate is unavailable or damaged, the path policy has changed, or a previously trusted commit is now neither trusted nor approved. |

Treat an unrecognized result, a missing result, or a nonzero exit as a
refusal. After approval, callers can offer an ordinary Git integration of
the exact candidate into the host branch of the same name. Require a fresh
fetch of the reviewed branch from `remote` that contains the candidate
before integrating. A failed fetch or integration leaves approval in place.

## Configuration and version compatibility

Every project resource that outlives a single launch — both containers and all
three project networks — carries a `jailbox.config-digest` label: a SHA-256
digest of the exact jailbox version, the effective machine configuration
values, and the identity of the selected Containerfile. A launch recomputes
that digest and refuses before creating or reusing anything when a surviving
resource carries a missing, malformed, or different one. `jailcore stop`
clears incompatible containers and networks while preserving persistent homes.
The comparison includes resources outside the requested network mode.
Resources created by
a jailbox release from before the digest carry no label at all, so they are
incompatible too; the refusal names each one and the command that clears it.

The home volume is deliberately exempt from the digest. Its retention metadata
is checked separately, and its containment comes from the mount and runtime
policy applied at every launch. Persistent home content therefore survives
configuration and version changes.

**The digest covers references, not content.** A mutable or re-pulled
`DEV_IMAGE` tag, edited Containerfile bytes, and changed build-context
contents never change it; the configured values and the Containerfile's path
do. `jailbox.conf` formatting — quoting, spacing, comments, an explicitly
spelled default — does not change it either, because the digest is taken over
effective values. A path is not formatting: it reaches the digest when it is
listed in `READONLY_PATHS`, `WRITABLE_PATHS`, `REVIEW_REQUIRED_PATHS`,
or `PROTECTION_ANCHORS`, even when the path is absent.
Reordering `EGRESS_ALLOW` is stable because that allowlist is a set. The path
arrays are serialized in declared order, so reordering any of them changes
the digest.

**Version binding is deliberately conservative.** It stops a new release from
resuming containers whose immutable Podman settings were created under older
hardening rules, so a stamped release and a development build never share a
digest, and neither do two different stamped releases. Every unstamped build
reports the same `dev` token — including an install made from a source
checkout — so distinct source revisions are not distinguished by the digest.

**Ordinary reuse does not build images.** `up` and bare launch validate
configuration, resource compatibility, SSH, and runtime security, then reuse or
resume existing containers. They build only the images needed for missing
containers. Edited Containerfiles, copied build-context files, and manually
re-pulled image tags alone do not prevent reuse or update existing containers.

**Use `jailcore stop` followed by your original launch command to rebuild.** This removes the
existing containers and SSH credentials, builds from selected inputs, and
creates a new generation. Stop preserves persistent homes and deletes
ephemeral homes according to their recorded retention policy.

Builds can fetch missing base images and update the local image store and
derived tags. Automatic registry refresh is not performed; rebuilding does
not guarantee registry freshness or reproducibility. For home replacement, follow the
[retention and recovery instructions](#lifecycle).

## Versions and releases

`jailcore --version` prints one line, such as `jailbox 0.8.0`, without reading
project configuration, requiring Podman, or changing runtime state. Unstamped
source checkouts and installations made from them print `jailbox dev`. Release
packages carry a `VERSION` build artifact; install and update preserve it.
A malformed stamp fails with a diagnostic on stderr and no stdout output.

The frontend compares its compiled version with the bundled core's exact output before delegation. Both development builds report `dev`, which cannot distinguish revisions. Rebuild them together.

The release version is also the API/schema version. Before 1.0, interface
additions receive patch bumps and removals or breaking changes require minor
bumps. Consumers can pin a minor line, for example `>=0.8.0,<0.9.0`. After
1.0, additions require minor bumps and breaking changes require major bumps;
consumers can pin a major line. Other changes default to a patch.

The automatic minimum compares keys (including type and namespace), commands
and flags per executable, machine output fields and `review-apply` results.
Removing or renaming an item, moving it between executables, changing a key's
type or namespace, or changing a field's type or order breaks compatibility.
New keys, commands, flags and results are additive. New fields are additive
only where previous readers can ignore them. This includes trailing
`connection-info` records and optional `review-prepare` fields. An extra word
in `status` or column in `config-schema` breaks the format. Help, defaults
and lifecycle test membership do not affect the minimum.

Maintainers review the draft notes and optional local Codex recommendation
before choosing a bump. They can raise the minimum for behavioral changes
such as rejecting valid inputs or changing the meaning of a review result.
Advice never changes the version automatically or appears in published notes.
CI repeats the comparison without Codex.

### Installing a fixed release

Download `install.sh` from the selected tag. A saved installer keeps using
its release's assets after a newer release is published.

```bash
version=vX.Y.Z # Replace with the desired published tag.
curl -fsSLO "https://github.com/francoisnt/jailbox/releases/download/$version/install.sh"
bash install.sh
```

The installer selects `jailbox-latest-OS-ARCH.tar.gz` and verifies it against
that release's `SHA256SUMS`. Each release also publishes the same archive as
`jailbox-vX.Y.Z-OS-ARCH.tar.gz`. The supported hosts are Linux and macOS on
amd64 and arm64. Release installations include the host and sandbox programs.
