# Understanding jailbox

This guide explains how jailbox turns a development image into a sandbox, why
it sometimes refuses to reuse one, and how its tests establish those promises.
Read the first six sections in order; use the glossary when a term is unfamiliar.
The [README](README.md) introduces the development workflow; detailed user guides
live in [docs/](docs/development.md), and
[CONTRIBUTING](CONTRIBUTING.md) explains how to run and extend the tests.

- [Current behavior](#1-current-behavior)
- [Components and responsibilities](#2-the-pieces-and-who-owns-them)
- [Resources and identity](#3-resources-storage-and-identity)
- [Configuration and compatibility](#4-from-configuration-to-effective-policy)
- [Complete launch walkthrough](#5-a-complete-launch-from-request-to-editor)
- [Attachment, cleanup, and failure](#6-attachment-stopping-cleanup-and-failure)
- [Containment](#7-how-containment-works)
- [Testing strategy](#8-why-the-tests-have-six-gates)
- [Installation and release](#9-installation-versioning-and-release)
- [Glossary](#10-glossary)

## 1. Current behavior

The machine commands and editor frontend are separate layers. Machine modules
live in `cmd/jailcore/`, frontend modules in `cmd/jailbox/`, and shared public
interface declarations in `internal/configapi/`. Both programs import the same
declarations. The package's `cmd/print` program emits versioned JSON for
documentation and tests. The Go maintenance command in
`internal/cmd/apidiff/` runs that printer from each release revision
and uses one comparison for version selection and release notes.
The [release instructions](CONTRIBUTING.md#release-requests) cover the
one-time exception for v0.5.2.

Bare launch and `--no-editor` share file policy, host permission checks,
public `up` and `connection-info` children, and the launch summary. The frontend
keys grants by physical project ID before launch and checks that ID against
the connection response. Both programs use `internal/hostinputs` to compute a
private checksum of the host permission inputs. The frontend discards any
inherited value and supplies its own. Core reads and unsets it at the start
of `up`. The checksum constrains the exact inputs core may use.
It cannot grant authority and stays outside the resource compatibility
digest. Core verifies staged setup files and captured policy,
and keeps Git addresses and scope checks in the host-only part of the SSH
generation. Review refresh and relay transfers use the same checks. The
retained manifest supports local approval and delivery after stop without
retaining those addresses or checks.
Only editor launches add bootstrap hosts and open the editor.

`--config PATH validate` composes file policy for public machine validation.
Machine commands consume environment configuration only. `init` creates a local
configuration without Podman or sandbox-state inspection.

File `EDITOR` selects the editor, otherwise discovery prefers Codium then Code.
Preflight checks the
selected executable and Remote SSH extension before lifecycle calls. Editor
settings maintain the connection endpoint and disable agent forwarding.
The SSH server supplies filtered proxy settings and a one-use marker.
The registered account shell consumes the marker, applies the development
image's declared environment from the wrapper and starts Bash. Nested
invocations keep the session's settings. Client variables are ignored.
Core passes the live proxy address through the container environment and
validates it on reuse; startup validates the address before creating SSH options.

Core also owns the Git relay. The
sandbox works in an independent clone and uses normal Git commands and editor
Git tools. The relay transfers Git data between that clone and host-managed
repositories, using host credentials without sending them into the sandbox.
The host fetches passing branches from a separate read-only review remote.
Host review records approvals in private state alongside the relay caches.
The default hold mode refuses upstream pushes; direct mode permits publication.
Core opens a dedicated SSH connection with a reverse Unix socket only for
the active relay. The host accepts Git transfers and readiness probes on that
socket.
See [Git in the sandbox](docs/development.md#use-git-in-the-sandbox) and the [relay trust boundary](docs/security.md#git-relay).

One Go module at the repository root contains all three programs. The core program handles
the Git relay and the host review remote, and encodes SSH command
arguments. The container program decodes those arguments and serves the
sandbox Git relay interface. Both use the
shared codec in `internal/` and require the caller's release version to
match. The Go frontend runs only the bundled Go `jailcore` through its public CLI, checking exact versions before delegation.

This is one repository, two installed commands (`jailbox` and `jailcore`), and one release.
The frontend/core boundary is a division of responsibilities inside that product.

## 2. The pieces and who owns them

```mermaid
flowchart TD
    Human[Developer and jailbox.conf] --> Frontend[Editor frontend]
    Frontend -->|public CLI child processes| Core[Machine core]
    Automation[Orchestrator and environment policy] -->|public CLI| Core
    Core --> Podman[Podman: images, containers, networks, home volume]
    Core --> SSH[SSH: pinned connection and validation]
    Frontend --> Editor[Local editor and isolated profile]
    Editor -->|Remote SSH| Sandbox[Development container]
    SSH --> Sandbox
    Podman --> Sandbox
```

The host is the machine running jailbox, Podman, SSH, and the editor. The
sandbox is a container on that host. Podman creates and inspects resources;
jailbox decides which operations are permissible and with what settings.
An orchestrator is another caller of the same public commands. A first-party
orchestrator is planned.

| Owner | Responsibilities | Implementation location |
|---|---|---|
| Frontend | Parse files; select and check the editor; compose policy; obtain connection records; create isolated editor settings; launch the editor; create initial config | `cmd/jailbox/` |
| Core | Validate environment policy; identify resources; build/select images; enforce lifecycle, mounts, network, SSH, Git relay and attachment rules | `cmd/jailcore/` |
| Shared public declarations | Configuration keys, defaults, command membership, help, machine outputs and review results | `internal/configapi/` |
| Container programs | Install wrapper dependencies, start SSH, check live sessions and proxy routes, support remote execution | `cmd/jailbox-container/` |
| Maintenance and tests | Package releases, check declarations, construct fixtures, verify behavior | `scripts/` and `tests/` |

Under `cmd/jailcore/internal/`, `commands` owns dispatch, sequencing and rollback. Each launch records attempted creations before mutation. Refreshing observations never clears that list. On failure the same launch checks which resources survived before removing dependencies.

`inventory` handles status and recovery, `resources` handles launch operations and `podman` supplies structured engine data. `compatibility` checks the project snapshot and `readiness` probes live services. `configuration` reads the environment, derives resource names, validates project paths and computes the compatibility digest. The schema command needs no engine or launch configuration.

Shared observations do not impose shared prerequisites on every command.
Inventory can report a running container with broken SSH credentials. Stop, reset and
clean use resource identity and their retention rules even when launch policy
is invalid. Attachment still requires the complete compatibility and readiness
boundary. Tests exercise production observations with independent expected
states and verify that failed inspection never becomes permission to mutate.

The frontend may know the public configuration keys. It must not inspect Podman,
read core's private state files, or call private core operations. Running
`jailcore connection-info` is how it obtains validated connection information.
The separation prevents a second, subtly different implementation of readiness
and recovery from growing inside the editor workflow.

Public declarations are the source of membership. For example, adding a
configuration array must either propagate into a consumer automatically or
fail because that consumer has not declared how it handles the new array.
An omitted mapping must not silently weaken validation or test coverage.

## 3. Resources, storage, and identity

A development **image** is the filesystem template containing the user's tools.
The wrapper image builds on it, adding OpenSSH and generic attached-development
dependencies. A **container** is the resulting runtime object: it can exist
while stopped, and restarting it does not create a new object. Image changes
do not replace an already-created container.

`DEV_IMAGE` selects an existing image reference and takes precedence over
Containerfile selection. Otherwise jailbox uses explicit `DEV_CONTAINERFILE`,
or searches `Containerfile`, `Dockerfile`, `.devcontainer/Containerfile`, and
`.devcontainer/Dockerfile` in that order. A build context supplies the files the
build can use; `DEV_TARGET_STAGE` selects a stage in a multi-stage build. The
selected development image needs a usable shell and supported package manager
so the wrapper can install its dependencies. A minimal production image may
therefore be unsuitable even when its application runs successfully elsewhere.

| Resource | Purpose | Lifetime |
|---|---|---|
| Development container | Runs the unprivileged SSH daemon and development processes | Reused or resumed until explicitly removed |
| Proxy container | Filters HTTP(S) requests in egress mode | Needed only for filtered networking |
| Plain network, or internal and external networks | Connect the selected topology | Project-scoped; cleanup considers all three names |
| Home volume | Holds `/home/jailbox` data such as installed editor servers and user files | Persistent by default. Only a recorded `true` for `jailbox.ephemeral-home` triggers removal on `stop` |
| Portal | Private host directory under `jailbox/portals/<container-name>` mounted writable at `/portal` outside the clone and home | Survives stop and reset. Full cleanup deletes it before the project identity record. |
| Project bind mount | Exposes the sandbox clone at `/home/jailbox/project` | Writes affect the mounted working tree |
| Sandbox Git clone | Independent working tree and Git metadata, initialized from the host's committed state | Retained by `stop`; deleted by `--clean` |
| Relay mirrors and host review state | Transfer and validate branches without running host Git in the sandbox clone | After the first successful refresh, stopped fetches recheck the available branches even if a later refresh failed. Approval records persist until `--clean`. |
| Project path rules | Advisory clone permissions and enforced relay publication rules | The launch rules are mounted read-only at `/run/jailbox/path-policy.txt` until the container is removed |
| Host runtime state | Holds SSH credentials/configuration and other project state outside the checkout | SSH generation follows the container; full cleanup removes project state |
| Derived images | Cache built development, wrapper, and proxy images | Retained by `stop`; exact derived names removed by `--clean` |

Launch inputs still come from the original host project.
First launch takes the transfer and review locks before cleaning up and
creating the clone. It fills independent caches from the unpublished
clone and publishes the clone last. An initial fill marker distinguishes
disposable incoming data from an interrupted review. Launch clears it
before the sandbox can send work. A mirror needs a successful remote
refresh and an isolated copy of its branches and tags before use.
Core checks the portal source, write access and private propagation, and
compares its directory identity with the label saved at container creation.
The SSH session checks the live mount flags. The frontend asks `jailcore portal`
for the host path to open or check before cleanup. A nonempty portal counts
as saved state even if no other project files remain. Rollback removes a
new portal only if empty and no development container survives.

The sandbox works in one writable clone mount with advisory file permissions.
The clone contains only committed host work at creation; subsequent host commits reach it through Git
remotes. Host review import is explicit, not a live working-tree sync.

The project ID is the first 12 lowercase hexadecimal characters of a SHA-256
hash of the physical project directory path. A readable directory-name slug
helps people recognize Podman names; the hash distinguishes projects. Moving
the checkout changes its identity. Cleanup from the new path does not discover
resources belonging to the old path.

Resource names locate objects; they do not prove ownership. `stop`, `reset` and `--clean`
act on exact derived names, even if another host process created the occupant.
Labels cannot authenticate objects against someone with the same Podman
authority. The sandbox is kept away from that authority by never receiving a
Docker or Podman socket.

## 4. From configuration to effective policy

Core takes configuration from `JAILBOX_CONFIG_*` environment variables. Scalars
have one variable; arrays use contiguous numbered members beginning at zero.
An empty bare array variable means an explicitly empty array. Unknown names,
gaps, malformed indices, and invalid values fail before lifecycle mutation.
Absent keys receive declared defaults. Configuration is data and is never
executed as shell code.

In the frontend, the human workflow is:

1. Resolve the project and selected file using strict path and symlink rules.
   Launch still requires the default `jailbox.conf` even when another file is
   selected, so the container cannot create future launch policy at that path.
2. Parse the file's strict `KEY=value` grammar. It has fewer accepted value
   characters than environment configuration. The parser
   rejects NUL bytes and rejects other ASCII
   control characters in values.
3. For an editor launch, use `EDITOR` from the selected configuration file.
   If unset or empty, choose installed Codium, then Code. An invalid or missing
   explicitly selected editor causes refusal, not fallback. Check the selected
   executable and Remote SSH extension
   before lifecycle calls. CI version pins are evidence of testing,
   not runtime version limits.
4. Compose machine policy from the file: add required editor download hosts
   only when filtering is enabled, and add the default and selected in-project
   configuration paths as automatic protection anchors. Deduplicate hosts while preserving explicit path order and repetitions.
5. Remove inherited `JAILBOX_CONFIG_*` variables from the child environment,
   insert the composed policy, and preserve unrelated environment entries.
   If policy was ignored, report variable names on stderr without their values.

This final result is the **effective policy**. The
[editor download hosts](docs/development.md#outbound-hosts) must reach the
launch summary, compatibility digest and actual proxy filter. A headless
file launch adds no editor hosts. An empty allowlist means unfiltered networking, so choosing
an editor must not silently turn it into filtered networking.

Explicit file validation uses the same headless composition and calls
core `validate`; `jailbox --config jailbox.conf validate` checks the default
file. `jailbox validate` defaults to that file. `jailcore validate` checks environment policy. `validate` checks
configuration and local inputs; it does not prove an image builds, an editor is
ready, or a sandbox is healthy. `init` copies an embedded template of all settings
and their defaults, then appends project-specific protection suggestions,
without overwriting an existing destination. Its protection suggestions are
comments, not enabled policy. When none of the four automatically discovered
build-file paths exists, it also creates a minimal Debian Containerfile from a
template embedded in the frontend. Initialization does not build or pull an image.

The init suggestions, in order, are `.env`, `.git/hooks`, `.git/config`,
`AGENTS.md`, `CLAUDE.md`, and `.github/workflows`, including only candidates that exist.
Selecting suggestions means adding their paths to the single live
`READONLY_PATHS=` assignment; uncommenting multiple assignments would violate
the parser's duplicate-key rule.

### Identity, compatibility, and builds answer different questions

| Question | Evidence |
|---|---|
| Which project's resources should this command inspect? | Project path identity and derived names |
| Were those resources created for this version and effective policy? | Configuration digest labels |
| Are their settings and live services still safe and usable? | Structural and health validation |
| Does a new container need a newly built image? | Missing-container decision and selected build inputs |

The digest includes the exact jailbox version, effective machine configuration,
and selected Containerfile identity. It covers
**references, not file contents** for build inputs:
editing a Containerfile at the same path or updating a tag does not make an
existing container automatically rebuild. `stop` followed by a fresh launch
creates a new generation. Building may use caches and does not guarantee
registry freshness or reproducible bytes.

The digest treats egress hosts and Git relay permissions as sets. It preserves
the order and repetitions of all configured path lists, including protection
anchors and review-required paths. Each time core checks project paths, it
derives clone permissions, relay publication policy and sandbox rules file
from the same declarations. Before creating a container, core checks the
paths again because they can change during image preparation. Proxy rendering
and reuse comparison sort and deduplicate hosts in bytewise order, matching the
digest's set semantics. The frontend adds editor bootstrap hosts to the explicit
policy supplied to both the digest and filter.

The digest labels both containers and all three network roles, including
survivors from a previously selected network mode. It does not label the home
volume: home retention and compatibility are checked separately. A matching
digest is necessary for reuse, but it never substitutes for health checks.
All unstamped source builds report `dev`; the digest does not distinguish their
individual source revisions.

For a concrete example, suppose a healthy sandbox was launched from a file
allowing `example.com` with Codium selected. The frontend applies these rules:

| Next action | Expected consequence |
|---|---|
| Add a comment to the same config file | Effective policy stays the same; healthy reuse remains possible |
| Reorder or repeat the same allowed hosts | Same set; healthy reuse remains possible |
| Switch to Code, adding different bootstrap hosts | Effective policy changes; launch refuses until explicit stop and relaunch |
| Switch editor when all needed hosts were already explicitly listed | Host set stays the same; selection alone does not force replacement |
| Select another in-project config file | Its added read-only anchor can change policy even when file contents match |
| Edit the Containerfile at its existing path | Does not rebuild the existing container; use stop and a fresh launch |

In every reuse example, home, structure, and health checks still apply. A policy
match never overrides damaged state.

## 5. A complete launch, from request to editor

### Before creating or starting resources

Core establishes project identity, loads policy, checks required tools, and
validates protected paths. It inspects home retention before digest mismatches:
a persistent-to-ephemeral change requires replacing the home. It then computes the digest and compares
every surviving policy-bearing resource.

Core inspects container/network structure and SSH material to decide whether
the state can be reused, resumed, or completed. Missing dependencies underneath
surviving objects are not silently reconstructed when that would violate their
creation contract. Broken inspection is an error, not evidence of absence.

Within a read-only phase, core reads Podman inspection JSON by resource
type and reuses the resulting observations for labels, state, networks,
and mounts. It confirms each omitted resource with a Podman existence
check, and uses a fresh observation after launch changes resources.
Recovery observes survivors separately before removing anything.

A stopped development container must be able to use its published port before
core builds images or starts resources. Existing running services undergo their
required health checks. For a fresh container, core selects the host SSH port
after preparing the images and before generating SSH files. Image builds can
change the image store before container or network mutation begins.

### Creation, resume, and readiness

For an eligible launch, core tracks attempted creations so failures can be
cleaned up safely. It creates or reuses the required networks and proxy,
prepares runtime mounts and SSH material for a new development container,
prepares or reuses the Git clone and relay state, mounts the clone, creates or reuses the home volume, and starts the development container.
A compatible stopped development container is started with its existing
generation instead.
Core reconnects a stopped container to the Git relay after retiring the
previous service and draining its transfers.

The Go container program installs packages and creates the managed account as
root during the image build. At startup the static Go executable selects a system search path,
the managed home, image time zone, wrapper version and proxy input. Running as the managed user, it
checks its version, the authentication
and policy mounts, key pair and writable daemon storage, reconciles advisory
permissions, then replaces itself with the foreground SSH daemon. It does not repair keys or invent replacement identities at startup.

Core verifies the inspected SSH publication before connecting. It then waits
for pinned SSH authentication, validates the resulting structure and live
development/proxy services,
and performs final readiness checks. For relay launches, it synchronizes
managed Git remotes on new containers before starting the relay. The same
edit removes jailbox's previous hooks so an outdated helper version cannot
block commits if the later SSH check fails.
Podman runs the installed helper directly for these updates and permission
repairs. Launch always checks the full clone inventory. Git hooks skip
that work when the root is writable and there are no read-only paths.
The helper clears unrelated settings before looking up tools.
The image supplies Git and OpenSSH. The same account owns the home and
clone, so shared files and image tools can still affect both environments.

On every relay launch, including reuse and resume, one bounded SSH command
checks the developer's Git after setup. Git evaluates conditional includes
against the installed remotes. The helper then clears the session environment
and uses the image Git to update advisory hooks in the intended clone.
Review serves that clone through the installed helper over SSH. SSH still
runs the account shell first. Session and proxy checks observe the developer's
settings, and attachment performs no repairs.

Allowed upstream website availability is
advisory; required local isolation and proxy checks must succeed. A website being
unreachable is never proof that isolation is working.

Core runs configured setup only for a newly created home and only after
readiness checks. The volume label identifies the generation that requires
setup. A matching completion file in private host state is published
atomically after the setup command succeeds. A missing or mismatched file
blocks reuse and attachment. Older homes and homes created without setup can
be reused without a completion file.

Core snapshots the optional host provider before starting the development
container, then runs it from the project root. It buffers stdout privately in
an unlinked file and waits for the provider to succeed. The setup command
reads those bytes over the same authenticated SSH transport as `exec`.
The configuration digest includes the selected paths. Script contents and
provider output are outside the digest.

Once the sandbox is ready, core updates an advisory SSH port record outside
the SSH generation. Future fresh launches can reuse that port. Attachment
uses the running container's validated mapping to check the SSH files.

### Editor attachment after up

After `up` succeeds, the editor frontend calls `connection-info` with the same
composed environment. This child independently validates current state; success
from the previous process is not cached evidence. Failed validation prevents
editor launch, even though `up` succeeded.

After validating the records, the frontend saves only the launch mode under `jailbox/launch-modes/` in host state. File-driven shell and exec rebuild policy using this mode without editor discovery. Core checks exact compatibility even for missing or stale mode data. For an editor launch, the frontend then updates an isolated editor
profile under `${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/editor-profiles/`,
and opens Remote SSH using the reported configuration, host, and path.
HuJSON preserves developer settings and comments, including `http.proxy`. Only the SSH config path and disabled agent forwarding are maintained on reopen. Port forwarding and permission indicators are initial defaults. JSON must
preserve accepted paths containing quotes or backslashes. Failed settings
publication preserves the prior file and prevents launch.

Editor preflight checks host prerequisites; it does not certify that the chosen
development image supports the editor. In particular, Alpine requires VSCodium
in the supported matrix.

### What `up` does with different states

| Observed state | Result, assuming all other checks pass |
|---|---|
| No sandbox resources | Create a new sandbox and SSH generation |
| Compatible stopped containers with a recoverable or inactive relay | Resume without rotating credentials |
| Compatible, healthy running containers | Reuse without restarting or rebuilding |
| Eligible partial inventory, such as a missing proxy on valid networks | Complete missing dependencies in order |
| Changed digest, broken SSH material, invalid structure, or required health failure | Refuse with recovery guidance |
| Failed resource inspection | Refuse rather than treat failure as absence |

This table summarizes decisions, not every possible combination. The lifecycle
matrix supplies the detailed adversarial cases.

## 6. Attachment, stopping, cleanup, and failure

### Inspection and attachment are different

`status` reports an inventory category, not readiness: `absent` means none of
the named containers, networks, or home exists; `running` means the development
container reports running; `stopped` covers other present inventory, including
a retained home with no container. `running` does not mean
SSH works, mounts are safe, or policy matches. `config-schema` describes accepted
machine keys and their types. Neither substitutes for attachment validation.

`connection-info`, `exec`, and `shell` share checks for effective policy,
resource compatibility, SSH generation, hardening, mounts, and live services.
They do not create, resume, or repair sandbox resources. `exec` and `shell`
then run user code, which can of course modify writable files inside the sandbox.

Consecutive live checks in the development container share one SSH
session. Attachment batches the Git relay proof with session validation. Each check has a framed result so the host can distinguish
it from other checks and from diagnostics, which go to stderr. These checks
run with the sandbox user's permissions. The host verifies the ordered results
and the SSH exit status before moving on. The relay proof is judged on
the host and bound to the container generation. The host sends the challenge
and keeps the expected response locally. Proxy route and denial checks run
together inside the proxy.

| Command | Result after validation |
|---|---|
| `connection-info` | Returns [validated connection records](docs/automation.md#connection-metadata-and-local-validation) without attaching |
| `exec [--] CMD [ARG...]` | Literal argv and binary stdin over SSH; no implicit login shell or PTY |
| `shell` | Interactive login Bash with a remote PTY; local stdin/stdout must be terminals |
| `ssh-config` | Human connection instructions; not a validated machine-data interface |

An environment caller attaching after a frontend launch needs the same effective
policy, including bootstrap hosts and file anchors. Core does not read the
frontend's file to reconstruct it. A different source for equivalent effective
values is acceptable; an actual policy difference is not.

### Stop, reset and clean

`jailbox stop` removes project containers and networks. SSH material is removed
after its development container. Images and unrelated runtime state remain.
The home is removed only when its recorded policy is ephemeral.
The portal, sandbox clone, the host's copy of its branches and review approvals remain.
A new or replacement copy has no marker until its first successful refresh.
Under the review lock, each later refresh marks the copy unfinished before
Git can prune branches and marks it complete on success. Every host review fetch
rebuilds the checked branch list under that lock before serving it, even
after an interrupted deletion or update. The relay
service is retired before resources are removed.

`jailbox reset` shares stop's teardown and first warns that all home contents
will be lost. It deletes even a persistent, legacy or corrupt-label home and
clears the setup record once the volume is gone. It preserves the portal, sandbox clone,
relay state, review remote, approvals, port record and images. The next launch
creates a home and runs configured setup.

`jailbox --clean` also removes the portal, project runtime state, the sandbox clone,
the safely removable review remote and its tracking refs, and exact derived image
names. All three commands ignore launch configuration, preserve editor profiles and probe targets before deletion. The frontend asks before reset or full cleanup. Only after core succeeds does it forget the launch mode for all three commands and clear permissions for reset and cleanup. Direct core calls leave frontend state untouched. Stop and reset also require
successful home retention inspection. A partial removal can be retried.

Legacy unlabeled homes are persistent. A corrupt label makes stop warn and
preserve the home. Launch and attachment check for incomplete setup before
offering reuse under a matching retention policy. See [home recovery](docs/automation.md#lifecycle).

Core confirms container removal or absence before review cleanup. A failure to establish absence leaves the registration available for retry. The receipt identifies the remote and repository. Under the registration lock, cleanup and confirmed uninstall check Podman mounts against the checkout and shared Git directory before starting Git. They disable file hooks and the filesystem monitor for removal and skip configured hooks. If safety is uncertain, they warn and leave the remote in place. Uninstall leaves containers running.

### Rollback is bounded cleanup

During launch rollback, core ignores further HUP, INT and TERM to finish cleanup and preserve the original failure. A hung cleanup can require forced termination and a subsequent stop or full cleanup.

A refusal before lifecycle mutation preserves sandbox resources. After a start
or creation attempt, failure cleanup removes only invocation-created resources
that survivors no longer need. It does not undo an image build, erase all home
writes, or stop a pre-existing container merely because this invocation resumed
it. A new proxy may need to survive for a pre-existing development container.
Failed container removal also means its credentials must remain.
Rollback removes a clone created by the failed invocation, but preserves an
existing clone with its unpublished or uncommitted work.
Rollback can remove a fresh persistent home if the input provider fails before
the sandbox script starts. Once the sandbox script may have written into that
home, rollback preserves it. An unfinished home remains ineligible for launch
and attachment until recovery.

Forced termination can leave partial state. A later command applies the same
inspection and recovery rules. Cleanup errors must be reported without turning
the original failure into success. This is why tests inspect surviving objects
and run real recovery, rather than checking only a nonzero exit code.

### Concurrency and time

Callers must serialize lifecycle mutations for each project and exclude them
through dependent sequences such as `up` followed by `connection-info`.
Concurrent frontend launches, stops, resets and cleans for one project are unsupported.
The frontend adds no lock around the sequence and cannot exclude another
terminal or automation process. All callers must cooperate. Successful checks
do not create an atomic transaction or protect the resulting editor session
from a later `stop`, `reset` or `--clean`. Different projects can proceed independently.
Disconnecting SSH also does not guarantee every remote process has terminated.

## 7. How containment works

The development container has a read-only root filesystem, dropped Linux
capabilities, and `no-new-privileges`. Its writable areas include the project,
home volume, portal, and designated temporary filesystems. Protected project files are
checked for publication by the relay. Core protects its known build inputs;
the frontend contributes anchors for the policy files it consumes.
Launch and attachment reject a project that contains the host home or jailbox
state directory, or lies inside jailbox state. Explicit configured paths
cannot contain symlink components. Symlinks inside configured directories do
not extend protection or introduce host mounts; see the
[path rules](docs/security.md#important-realities).

In unfiltered mode the development container has normal outbound networking.
In filtered mode it attaches only to an internal network with no direct external
route. The proxy attaches to the internal and external networks and listens
only on its assigned internal IP. Core derives the URL and CONNECT patterns
and the direct destination rules from the same list. It checks both files
before reuse. See
[network enforcement](docs/security.md#network-enforcement).
HTTP(S) clients use core-generated proxy variables in SSH
sessions. Jailbox leaves personal client configuration files alone.
The editor receives the validated proxy endpoint, never the allowlist as an
editor setting. The live endpoint matters because subnet collisions can require
a different internal subnet from the initially derived candidate.

SSH uses a fresh client/server key generation for each new development-container
object. The client private key stays on the host; server keys and authorized keys
are mounted read-only into the container. Host-key checking pins the server
identity. Resume keeps the same keys and validates their metadata and contents.
Both the generated client configuration and dedicated server configuration
explicitly disable agent and X11 forwarding. Generated editor settings also
disable agent forwarding.

The trust boundary excludes a malicious host process with the user's authority.
The writable project and persistent home are also not reset to known-clean
content between sessions. Project policy is trusted when read; later host edits
are not continuously monitored. Read-only overlays restrict container writes,
not writes by the host. Consult the [threat model](docs/security.md) alongside
these mechanisms; proxy filtering is HTTP(S) mediation, not arbitrary packet
inspection or a promise to make allowed destinations harmless.

## 8. Why the tests have six gates

Each gate supplies different evidence. A stub can prove command ordering but
cannot prove that Podman really mounted a file read-only. A real container can
prove that mount while still missing an editor-specific startup failure.

| Gate | Main question | Approach and scope |
|---|---|---|
| `lint` | Does the source pass static checks? | Full ShellCheck, Ruff, Go formatting, and `go vet` |
| `portable` | Do local contracts, failure handling, and the distributed installation work? | Go tests, generated-file checks, product and harness suites, syntax, cross-platform builds, and install/update/uninstall |
| `runtime` | Does the actual container enforce security and support headless use? | Real wrapper images, hardening and negative-image checks, headless CLI end-to-end tests |
| `matrix` | What happens across partial, damaged, and interrupted lifecycle states? | Independently prepared Debian images, constructed inventories, injected failures and interruptions, observed survivors, explicit recovery |
| `editor` | Can the supported editor actually attach and operate? | Real editor and Remote SSH, profiles, task/proof behavior, supported image combinations and network modes |
| `relay` | Does the installed Git relay work without exposing host credentials? | Public CLI, disposable authenticated SSH and HTTPS Git servers, transfers, publication policies, review, interruption and cleanup |

The editor gate focuses on editor integration: opening the project, applying
isolated settings, bootstrapping through the configured proxy, and reopening
or resuming sessions through the public frontend. A remote editor task produces
the proxy-inheritance proof; a direct SSH probe cannot substitute for it.
The proof extension also reads effective settings through the editor API.
Runtime and matrix verify core SSH, networking, proxy enforcement, and sandbox
security. Editor tests rely on core readiness checks instead of
repeating those assertions. An SSH or network regression can still break an
editor test because the editor depends on that infrastructure.

Portable coverage has three owners within the same gate: frontend tests for
file parsing, editor selection, composition, child-command sequencing, connection
records, and settings; core tests for machine policy and lifecycle helpers;
and shared-product tests for declarations, boundaries, dispatch, packaging,
and installation.

`tests/run` validates prerequisites for all selected gates before running any.
No argument runs all six in order, stopping on failure. Runtime and matrix are
independent; editor prepares its own positive images, and relay prepares its
own development and server images. Pull requests and releases use all six.
The daily check of the newest release runs only the
editor gate. Python supports repository tooling and test fixtures.

### What makes a useful regression

Test the property users rely on: an earlier failure must prevent a later mutation;
a failed producer with plausible stdout is still a failure; a malformed record
must prevent attachment; a failed settings publication must preserve the old
file. Explicit status checks and cleanup ownership are part of the
architecture's reliability.

Portable fixtures isolate tools and record calls. Real integration tests observe
the engine and live services. Expected results must be independent of the
production decision being tested: asking the attachment command whether it is
healthy cannot also be the sole evidence that its verdict was right.

The lifecycle matrix derives commands from public declarations and requires
complete contracts and fault scenarios before scheduling them. It constructs
states, runs each command, checks non-mutation where required, observes
attachment behavior, and executes recovery. The matrix builds a separate core with the
`jailbox_matrix` tag. The core records named Go operations and can pause
after a mutation so the worker can interrupt it before the next step.
Git, SSH and Podman run directly during interruption sweeps.
Release checks reject builds containing these hooks. They do not cover
every instruction, internal filesystem write, or possible race.

Constructed-state and targeted-failure observations exercise status,
connection-info, exec, and shell. Discovered interruption sweeps exercise status
and full connection-info validation before and after their real recovery
sequence. Exec and shell share that attachment boundary; repeating both
transports at every fault point adds no new transport contract. Independent
fixture observations still establish expected outcomes, and every fault retains
its preservation and recovery assertions. Every concrete SSH defect proves its
own refusal and safe cleanup; explicit equivalent-recovery contracts share the
final relaunch proof through selected metadata and key-content representatives.
A shared proof is allowed only after independently checking the repaired
resource baseline, home data/labels, and unrelated runtime content. Observation logs identify which
workload ran; a failed readiness check cannot be recorded as success.

Frontend tests separately prove composition, child-command ordering, failure
propagation, editor selection, connection parsing, and the private-core boundary.
Bare launch and `--no-editor` delegate lifecycle work to `up`; they do not become
additional lifecycle matrix commands. The real editor gate also
proves that the public machine interface is sufficient for a working consumer.

Worker parallelism changes scheduling, not coverage. Each matrix worker owns
isolated projects and resources. The 50- and 150-case samples are useful bounded
measurements, but they do not pass the matrix gate. Compare like workloads,
repeat measurements, and hold concurrency fixed when measuring per-worker
resource needs. CPU/RAM scheduling allowances are not measured consumption or
enforced limits. Permission-sensitive tests explicitly set fixture modes and
run relevant cases under both `0022` and `0002` umasks.

### Where to follow the evidence

- [Core resource and assertion coverage](tests/core-verification.md), including
  observation workloads, negative controls, and benchmark limitations.
- [Frontend contract evidence](tests/frontend-verification.md), including
  reused portable coverage and the real runtime/editor integration cases.
- [Gate runner](tests/run) and [contributor test guide](CONTRIBUTING.md#linting-and-tests).
- [Lifecycle contracts](tests/lib/lifecycle/contracts.py),
  [constructed cases](tests/lib/lifecycle/rows.py), and
  [fault machinery](tests/lib/lifecycle/faults.py).
- [Container security/image tests](tests/integration/wrapper_images.py),
  [headless workflow](tests/e2e/headless.py), and
  [real editor workflow](tests/e2e/editor_smoke.py).
- [Machine configuration, digest and project path tests](cmd/jailcore/internal/configuration/),
  [file parsing](cmd/jailbox/policy_test.go), and
  [settings publication](cmd/jailbox/editor_test.go).

## 9. Installation, versioning, and release

Each archive ships two host commands, the installer, documentation and a version
stamp. The frontend embeds the project templates. Core embeds the wrapper and
proxy build files, proxy configuration and both Linux container programs.
The installer verifies both host versions before copying the bundle. The wrapper build stages the
Linux program for the development image's architecture. The proxy build
selects the architecture reported by the Podman engine and stages its own
copy. Both images check the version during the build. Podman's COPY layers
include the selected executable so changing its bytes invalidates the cache. Downloaded archives are checksum-verified; failed extraction
or copying stops installation. Packaging and installation regressions verify
that both programs and their documentation survive both steps. README ships with the runtime; the
architecture and contributor guides remain repository-only. See the
[bundle regressions](tests/unit/bundle_install.py).
Installed host commands run natively. The installer and build scripts support Bash 3.2. [Contributing](CONTRIBUTING.md#where-shell-still-runs) explains the remaining shell uses.

The release version governs machine-interface compatibility. External consumers
select a compatible version range and still validate response records. There is
one release version shared by both commands. Declaration
diffs help select release bumps, but semantic changes also need review because
an unchanged command name can acquire different behavior.

Release tooling and exact
version policy are described in the [automation guide](docs/automation.md#versions-and-releases).

## 10. Glossary

| Term | Meaning here |
|---|---|
| Allowlist | Exact names and explicit wildcard entries the HTTP(S) proxy permits when filtering is enabled |
| Anchor | A path that requires host review for publication when otherwise writable. |
| Attachment | Connecting to an existing validated running sandbox without lifecycle repair |
| Bootstrap hosts | Editor download destinations added by the frontend to an enabled allowlist |
| Canonical path | The resolved physical path used for identity or trusted input selection |
| Capability | A separately controllable Linux privilege; the development container drops them all |
| Child process | A separate invocation with explicit arguments, environment, output, and exit status |
| Composition | Turning file policy and frontend additions into the complete machine environment |
| Configuration digest | Hash binding resources to effective policy and the exact jailbox version |
| Container | Runtime object created from an image; it can be running or stopped |
| Core | Owner of machine configuration, lifecycle, security enforcement, and validated attachment |
| Effective policy | Final values after defaults and applicable frontend composition |
| Egress | Traffic leaving the sandbox; filtered egress must pass through the proxy |
| Ephemeral home | Home volume whose stored policy requires deletion on `stop` |
| Fail closed | Refuse when required evidence is missing or failed, rather than assume permission |
| Fixture | Deliberately prepared input, tool behavior, or resource state used by a test |
| Fault injection | Deliberately failing or interrupting an operation to verify refusal, cleanup, and recovery |
| Frontend | Human file/editor workflow that consumes the public machine CLI |
| Gate | A complete named group of required checks, not a single test or sample |
| Generation | Client/server SSH identities tied to one development-container object |
| Health | Required live-service evidence, beyond merely finding a resource |
| Image | Filesystem template used to create containers; rebuilding it does not replace them |
| Inventory | Observed presence and state of the project's known resources |
| Lifecycle | Creation, start/resume, reuse, and removal of sandbox resources |
| Machine interface | Public commands, environment policy, exit statuses, and structured output |
| Mount | A filesystem view presented inside the container, such as a project bind or home volume |
| Mutation | A change to resources or files; refusal tests distinguish inspection from mutation |
| `no-new-privileges` | Process restriction preventing execution from granting additional privilege |
| NUL framing | Records terminated by the zero byte, preserving values without newline ambiguity |
| Orchestrator | Automation coordinating sandboxes through the public machine interface |
| Persistent home | Home volume retained by ordinary stop and reused across generations |
| Policy-bearing resource | Container or network carrying the configuration digest label |
| Profile | Isolated local editor user-data/settings directory |
| Proxy sidecar | Separate container that forwards permitted HTTP(S) traffic |
| PTY | Pseudoterminal providing interactive terminal behavior for `shell` |
| Readiness | Required evidence that the requested sandbox is usable under its policy |
| Resume | Start the same stopped container while preserving its SSH generation |
| Reuse | Keep a compatible healthy running container without restart or rebuild |
| Rollback | Dependency-aware cleanup of attempted creations after failure; not a full transaction |
| Serialization | Caller coordination preventing overlapping operations for one project |
| Structural validation | Checking stored container, mount, network, and authentication settings |
| Stub | A controlled replacement for an external tool in a test |
| Threat model | The actors and powers the security design does and does not defend against |
| Tmpfs | Temporary memory-backed writable filesystem, distinct from persistent volume storage |
| Wrapper | The image layer and startup behavior adding jailbox's attached-development contract |
