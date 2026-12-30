# Backlog

Potential future improvements that are deliberately outside current
implementation plans. These are ideas to reassess, not approved designs or
commitments.

## Personal downloader settings

Recommend retiring routine edits to `~/.curlrc` and `~/.wgetrc` and their attachment checks after a reviewed migration for retained homes. Keep current management until then. SSH proxy variables sufficed for the tested tools and editors. The isolated network and allowlisting proxy still enforce filtering. A personal tool preference should not block access to the shell needed to fix it.

Linux runtime CI run 51504880681 at `717cbae` (artifact 17735886725) compared the shipped behavior with a disposable build that bypassed both synchronization and its readiness checks on Debian.

- With both files symlinked or containing incomplete managed blocks, the shipped build refused repeat headless launch, `shell` and `exec` in both network modes. All three succeeded without file management. Links and target contents survived both runs.
- With personal user-agent settings and no stale blocks, curl and wget behaved the same in both builds. Over SSH both reached `api.ipify.org` and `example.com` directly without filtering. With filtering both used the proxy, reached the first host and were denied the second. Personal settings survived mode changes.
- The shipped build removed managed settings when filtering stopped. In the disposable build, simulated old blocks pointing to an unreachable `127.0.0.1:1` overrode the session settings. Both tools failed with filtering off and again after it was enabled. This models a dead proxy in a retained home. The comparison did not test an upgrade or automatic cleanup.

Linux editor CI run 51502042996 at `218fb6a` used the same bypass with fresh homes and empty server caches. VS Code attached on Debian, Fedora and filtered Debian (artifact 17733399211). VSCodium attached on those three and Alpine (17733622396). VS Code logged completed server downloads. VSCodium logged successful installs with host download fallback disabled (`LOCAL_SERVER_DOWNLOAD=off`). During filtered installs the proxy connected to `update.code.visualstudio.com` and `vscode.download.prss.microsoft.com` for VS Code, and `github.com` and `release-assets.githubusercontent.com` for VSCodium. These destinations and timings match the backend downloads. The proxy cannot identify the encrypted content, and unfiltered sessions have no proxy trace.

For migration, remove only complete blocks matching a known jailbox-generated format from private, single-link regular files inside the sandbox. Preserve all other bytes, ownership and permissions. Leave links, modified or ambiguous blocks and files changed during inspection untouched. Keep shell access available and explain how to inspect and remove stale proxy lines manually. Verify repeated cleanup and switching both ways with retained homes before retiring management.

## Lifecycle safety

### Finding a retained sandbox clone

After `reset` and `--clean`, `status` reports `absent` in both cases. Only `reset` keeps the clone. Consider a simple way to tell developers whether a clone still exists without changing the machine inventory or running host Git in the clone.

### Recovery while preserving home data

Use home setup to recreate tools and preferences. Commit work frequently and push it when publication policy permits, or bring it to the host through review. Keep the existing protections for unpublished work. If recovery requires deleting a home with valuable files, prioritize practical manual instructions. Defer dedicated backup and restore tools until there is a demonstrated need.

Any later tooling must identify the right volume, pause writers, preserve content and metadata and verify the backup before proposing deletion. Report unreadable files or failed exports. Corrupt retention labels never authorize deletion or silent repair. Treat restored contents as sandbox-controlled and keep fresh SSH credentials and current policy and structure checks.

### Named project instances

Consider an explicit jailbox instance selector so one physical project can have
multiple independently managed sandboxes, with the editor frontend exposing
instances as named profiles. Derive resource identity from the physical
project identity and the validated instance name. Keep one project hash for
the physical checkout; deterministic names, not removable ownership labels,
establish identity.
Include a normalized instance-name component in every Podman container,
network, and volume name, as well as its SSH alias and runtime-state path. This
lets multiple configurations share the same project hash while Podman's name
uniqueness keeps their resources separate. Keep the effective configuration and
Containerfile identity in the separate compatibility digest rather than hashing
configuration into resource names. Preserve the current single-instance
behavior by default.

A later design must cover the selector for every lifecycle and connection
command, instance-aware deterministic resource and runtime-state names, SSH
aliases, `connection-info`, status and cleanup behavior, validation and
normalization of instance names, concurrent access to the same project
checkout, and migration from existing unqualified resources. Use a neutral core
concept such as an instance; the human-facing profile name remains owned by
the frontend.

### Lifecycle locking

Serialize lifecycle operations per project. Validation before mutation is a
check-then-act sequence, and the frontend runs `up` then `connection-info` as
two processes, so concurrent work can invalidate either decision.
Until locking lands, callers must coordinate per project and exclude lifecycle
mutation from dependent sequences such as `up` then `connection-info`. This
is a caller obligation, not an existing CLI lock; independent terminals can
still race. The future design must address the multi-command interval as well
as individual lifecycle commands.

Before implementation, write a dedicated plan defining lock scope and lifetime,
contention diagnostics and waiting limits, interruption recovery, and how the
frontend and external callers protect dependent inspection/attachment sequences.
Keep separate projects independent. Define ownership strongly enough that a
failed invocation cannot remove resources created by another invocation.

Include deterministic overlapping startup, stop, and clean scenarios at resource
creation, credential publication, and cleanup boundaries. Verify resource
ownership, retained home data, and recoverability, not only exit status. Extend
the existing gates: interruption of one operation and overlap between operations
are distinct dimensions. Concurrent read-only attachments remain covered by the
current attachment plans; supported concurrent lifecycle use begins only with
the locking contract.

Start with the Go core from 11.2.3. A per-project file lock held for each lifecycle command would stop two terminals from changing the same sandbox at once. Covering a sequence of commands, which the planned orchestrator needs, can follow separately.

### Recognizing a replaced project

A sandbox is tied to the project's path. If an unrelated project later takes that path, it can reuse the earlier project's home, cached credentials, sandbox clone and approval to mount the checkout directly. Consider asking before reuse when the project appears to have been replaced.

No check fully proves identity. Remembering a host commit requires running Git on a checkout the sandbox may have changed, and forks share commits. Comparing the identity of the project's `.git` entry on disk avoids running Git but needs testing across filesystems, linked worktrees and restored backups. Until then, `jailbox --clean` before replacing a project removes its saved state.

### Consolidated sandbox health check

Consider a read-only health-check command for the current project if practical
troubleshooting shows value beyond operational-command errors, configuration
validation, status, and ssh-config instructions. No command name or delivery
commitment is assigned. Cross-project discovery is a separate scope.

Potential value is a consolidated view of interrupted-operation leftovers,
damaged SSH generations, missing support resources, and recorded digest/home
metadata, including when project configuration is missing or invalid. Reuse
the existing inspection and attachment rules rather than create a second
health implementation. Every operational command must remain self-explanatory;
a health check must never be necessary to obtain its failure reason or recovery.

A future plan must distinguish observable consistency from comparison with an
explicit requested policy, and define absent, stopped, partial, and unavailable
evidence as well as exit behavior. Inspection failure is not absence or corrupt
home metadata and never justifies destructive cleanup. Safe checks should still
report independent facts. Recovery must respect recorded home retention.

Never pass unvalidated SSH configuration to transport: executable directives,
includes, symlinks, and unsafe permissions can turn diagnosis into host-side
execution. Skip live checks when safe transport cannot be established; do not
repair state or load policy implicitly to enable them. Preserve non-mutation,
secret-free output, bounded matrix snapshots, and independence of test oracles.

If explicit policy comparison is included, report only what the aggregate
digest establishes; it cannot identify which input changed. Reassess the
maintenance cost and overlap with attachment diagnostics before implementing.

### Host-side diagnostic history for editor disconnects

Consider bounded diagnostic collection saved on the host, outside the project
and container, to investigate intermittent SSH/editor disconnects and resource
exhaustion. Preserve evidence across container exit, replacement, and removal,
with explicit retention and deletion rules. Collect from the host where possible
so a failed SSH connection or exhausted container cannot prevent recording.

Recommended data to retain:

- UTC timestamps, project and container-instance identifiers, jailbox, Podman,
  host/kernel, editor, and Remote SSH extension versions, and effective resource
  limits, so evidence can be correlated across components and launches.
- Periodic memory usage, available peak usage, swap usage and limits, and cgroup
  `memory.events` counters, including allocation failures and OOM kills. Record
  counter baselines and changes rather than treating historical counts as a new
  incident.
- PID/thread usage and limits, plus `pids.events` limit-hit counters; the PID
  budget includes threads. Include CPU usage/throttling and available memory
  pressure indicators to distinguish hard exhaustion from prolonged contention.
- Timestamped Podman lifecycle events, container state, exit status and reported
  OOM state, plus bounded sshd/container logs. Where accessible, retain relevant
  host kernel OOM records identifying killed processes: an editor process can
  die while the container remains running.
- Relevant VSCodium/VS Code Remote SSH and remote-server logs, with frontend
  ownership of editor-specific collection, and a way to mark the observed
  disconnect time. Correlate with whether ordinary SSH remained usable.

Use private host storage with size/age limits and rotation, and keep collection
overhead low. Exclude credentials, environment dumps, and project contents;
define filtering for logs that may contain sensitive values. Preserve existing
sandbox protections without granting the container host-engine access. Report
unavailable counters, permissions, collection gaps, and unsupported platforms
explicitly; absent evidence must not be reported as absence of exhaustion.
Usage samples alone can miss short spikes, and an OOM event alone does not prove
the disconnect's cause. Reassess collection lifetime, opt-in/default behavior,
and diagnostic export before defining a public command or configuration surface.

### Per-input digest mismatch diagnostics

After aggregate configuration-digest enforcement lands, consider advisory
per-input hashes that can name covered configuration inputs which differ without
printing their values. The aggregate digest must remain the only attachment
security decision, and older or incomplete diagnostic metadata must fall back
to the ordinary aggregate mismatch message.

Publishing an input hash must be explicitly opted into after reviewing whether
the value may be secret or easily guessed; future configuration keys must not be
enrolled automatically. Any resulting diagnostic replaces 03.2.09.1's current
aggregate-only mismatch explanation and any health-check diagnosis above rather
than adding another overlapping message. A later design should settle coverage,
compatibility, metadata exposure, and honest reporting for inputs it cannot
compare.

## Trusted launch inputs

### New-home bootstrap

Plan 11.2.1 makes new homes persistent by default. Setup and its optional host input still run only for a new home. Reapplying setup to existing homes and running hooks on every launch remain deferred.

### Policy-aware project initialization

Consider extending `jailbox init` to seed `READONLY_PATHS` from existing
security-sensitive project paths, such as `.env`, Git policy files and hooks,
Gitea or GitHub workflow directories, and an in-project jailbox source
directory.

A minimal advisory variant — detected candidates written only as
commented-out suggestions, with nothing enabled — is now part of plan
03.2.11's `init` scope. This entry covers the remaining interactive and
flag-driven design that actually enables policy.

This needs a separate design because projects have different layouts and every
configured read-only path must exist. Decide whether initialization should:

- detect only existing paths from a documented candidate set;
- prompt interactively for each candidate or generate a deterministic
  non-interactive policy;
- provide explicit flags for automation and non-TTY use;
- show skipped absent paths without creating stubs;
- preserve stable output ordering; and
- distinguish paths protected automatically, such as the default config and
  exact used Containerfile, from additional paths written to `READONLY_PATHS`.

The current initialization plan deliberately creates the minimal
`READONLY_PATHS=` policy and performs no project inference.

### Trusted-input validation

Under the caller contract, extend core's Containerfile validation to
`DEV_BUILD_CONTEXT`, and require callers to validate and protect policy inputs
such as a selected `jailbox.conf`.

Project-reachable spellings with leaf or intermediate symlinks could be
rejected so a writable sandbox cannot redirect a later host invocation outside
the project. Directly selected external inputs would need an explicit policy.

## Filesystem race hardening

### Preserve file protection after host-side replacement

Investigate read-only file mounts disappearing during a running session.
In a reported v0.5.2 session, Podman still recorded read-only mounts for
`jailbox.conf` and `.git/config`, but both were absent from the live mount
table and the editor could modify `jailbox.conf`. Stop/relaunch restored its
protection. Host-side file replacement is a suspected cause, not yet reproduced
for this incident: Linux permits removal of a mount point when its underlying
entry is replaced from another mount namespace.

Reproduce with a disposable project before choosing a fix. Assess a read-only
project base with explicit writable directories, using existing `WRITABLE_PATHS`:
loss of an individual overlay then leaves the underlying path read-only unless
a writable ancestor exposes it. Protected files inside writable directories
still need a solution. Compare the workflow and repository-layout constraints
with the cost of a filesystem layer that enforces protection by path.

A host watchdog could detect loss and stop the sandbox, but cannot eliminate
the writable interval; do not present monitoring or launch-time revalidation
as continuous protection. Any eventual design must cover active editor sessions,
host replacement and rename behavior, and protections nested under writable
paths. Agree on the security contract and tradeoffs before implementation.

### Close validation-to-mount races

The current design can recheck paths immediately before constructing Podman
mount arguments, but Podman resolves those paths later. Explore whether
descriptor-relative filesystem APIs, lifecycle locking, or another design can
bind validation to the object ultimately mounted. Document residual host-side
races if they cannot be eliminated.

## Release and assurance

### Ruff and ShellCheck versions

During 11.5.2 in `plans/archive/`, the maintainer postponed consolidating both tools' version declarations. CI and the development image pinned them separately, so a local check could use a different version from CI. At the next authorized pin update, check whether the versions can share one declaration or whether a drift check would be simpler. Verify that a mismatch is caught.

### Release signatures and build provenance

Consider signing the standalone installer and each platform archive. Bind the distributed bytes to the source revision and trusted builder, verify before publication and document independent verification before running the installer. Evaluate GitHub artifact attestations backed by Sigstore. Retain checksums and fixed-tag installation. Test altered files, missing evidence and unexpected source or builder identities without publishing a release.

### Independent security assessment

Revisit a professional audit once the Go migration has settled and adoption or organizational use warrants it. Prioritize host execution permissions, Git relay trust and lifecycle transitions. Use the findings and coverage gaps from 11.6 to scope the work.

## Runtime isolation

### Configurable symlink handling

Consider optional symlink discovery, warnings, explicit target-coverage
enforcement, or automatic policy propagation. Plan 09 leaves destination
policy to users without scanning contained links. A future design must justify
the benefit and walk cost, define behavior for read-only, writable, and hidden
paths, and distinguish validation-time checks from runtime protection. Account
for broken links, retargeting, conflicts, host/container resolution differences,
and an option to ignore links.

### Hide gitignored paths automatically

Consider an option that hides every existing Git-ignored project path, so
local secrets such as `.env` stay out of the sandbox without listing each one
in `HIDDEN_PATHS`. Many ignored paths are build outputs or dependency folders
the sandbox must write, so a design must define exceptions, how they combine
with writable lanes, and what happens to ignored files created after launch,
since masks cover only paths that exist at launch. Determine ignored paths
without running host Git in the sandbox-modifiable checkout, or with a
documented safe invocation, and account for nested and global ignore files.

### Stricter network proxy

The current proxy checks the hostname in a request but cannot verify the name inside an encrypted connection. For code that deliberately abuses this, consider a separate strict mode that also checks the TLS server name, refuses private and reserved addresses after name lookup, connects to the same address it checked, and passes the encrypted traffic through unread.

Prototype before adding a setting. Squid was the leading candidate because it can check the TLS name without decrypting. It is a much larger component, and its `ssl_bump` directive is documented through Squid 7 but not Squid 8. Envoy describes its equivalent extension as unproven with untrusted clients. A proxy written for jailbox would add security-critical parsers to maintain. Never decrypt application traffic.

### SELinux development-container policy

jailbox currently uses Podman's private `:Z` relabel option on the project and
other bind mounts. On an SELinux-enforcing host, this allows the confined
development container to access the checkout, but it persistently changes local
filesystem labels that Git does not track or restore. Repeated private labels on
nested project overlays may also be redundant.

Reassess the development-container policy independently of the numbered path
and command plans. Compare at least:

- retaining private `:Z` labeling, ideally once on each independent bind source
  with nested project mounts inheriting the project label;
- using `--security-opt label=disable` and no `z`/`Z` suffixes for development-
  container binds, accepting that rootless Podman, namespaces, mount selection,
  dropped capabilities, and `no-new-privileges` become the principal host
  boundary; and
- exposing an explicit strict configuration choice between those modes without
  any silent fallback from private labeling to disabled labeling.

Keep the proxy container's label policy separate: it does not mount the project
and has no equivalent repository-relabeling concern. Any selected design must
document whether checkout labels persist after `stop`, `--clean`, failure, or
uninstall; must not attempt to guess and restore prior labels; and must be
tested on a disposable Fedora VM where `getenforce` reports exactly `Enforcing`.
Non-enforcing CI can report a skip but cannot verify the SELinux contract.

The numbered plans preserve the existing `:Z` convention in the meantime and
do not depend on resolving this investigation.

### Go migration and next release

The Go migration is complete. Plan 17.1.3 prepares the migration and plans 13 through 17.1.2 for release together as v0.6.0.

### VM execution (deferred)

The archived, unimplemented `12-go-vm-frontend-plan.md` preserves the VM specification for later: live
protected file sharing, guest Podman access, host-enforced egress, managed QEMU,
reusable guest bases, and host editor integration. Resume only with a practical
verification strategy for Linux, macOS, and Windows and a viable Windows
sharing mechanism. VM implementation and its acceptance requirements are not
part of the Go migration. Saved probe results and `debianimage/` remain design
inputs, not proof of full platform support.

## Git relay

### Requests to disable the pre-commit check

Keep the early warning for prohibited changes. Focus on reliable checks through the local relay. Revisit a setting to disable the hook only if developers ask for one. The existing `git commit --no-verify` workaround also skips the project's `pre-commit` and `commit-msg` hooks. The relay enforces publication independently.

### Shared child process exit detection

The relay service and its Git process supervisor duplicate the Linux and macOS code for waiting until a child exits while keeping its process ID reserved. Share that operation in a private core package. Keep shutdown and cleanup specific to each caller. Verify that the caller can still reap the child after the wait.

### Forwarded commit signing with host approval

Consider letting sandbox Git sign commits and tags with the user's host key,
with every signature approved by the user on the host and the request shown
as the commit or tag being signed. Signing is a trust point, so it must not
happen without that approval. This needs a host approval channel, which core
does not have. Until then, the `hold` mode of the Git relay
(`10.3-git-clone-relay-plan.md`) lets users review and sign on the host.

### Hand host branches to a running sandbox

For now, do most work in the sandbox. To share later host commits, push from the host to a shared remote and fetch or pull in the sandbox. Revisit direct transfer only if this workflow proves insufficient.

A possible fetch-only `jailbox-host` remote would expose host branches and tags, including future unpublished work on unrelated branches. Uncommitted edits would stay private, but hidden-path validation covers only the current host index and committed tree. Other history may expose hidden files. Refuse pushes even in `direct` mode and keep any such remote separate from `jailbox-check`, which serves no objects.

### Relayed Git submodules

Consider relaying private submodule fetches and pushes through the host.
Submodule addresses come from `.gitmodules`, which the sandbox can edit, so
relaying them with host credentials needs a list of allowed addresses taken
from host state, not from the sandbox. Public submodules already work through
the sandbox's normal network access.

### Relay transfers beside a relay-off worktree

With `GIT_RELAY_PROJECT_CONFIG=true`, relay transfers run host Git with the
repository's configuration. A sandbox launched without the relay in another
worktree of the same repository can edit that shared configuration, so a
relayed fetch or push from the first sandbox could run programs it names.
Host review refuses while such a sandbox runs, but only checks once, so a
sandbox launched just after the check is missed; relay transfers do not
check at all. Consider coordination across the shared repository, or
document the combination as unsupported.

### Shallow host checkouts

After plan 17.1.1, launch refuses a new relay sandbox from a shallow checkout and recommends `git fetch --unshallow`. Consider supporting shallow checkouts if users have projects too large to complete, or automation that always clones with limited depth.

The sandbox clone and the relay's copies would start with the same cut-off as the host checkout. Take cut-offs only from the host. One chosen by the sandbox could hide commits from the checks, so new ones must still be refused. `CheckHistory` refuses incomplete repositories today and would need to accept the host's cut-off without treating missing history as checked. Work out branches that start before the cut-off, forced updates, merges, host remotes with complete history, and a host checkout that is completed or cut again later. Keep every internal copy complete for complete checkouts. Compare the saved download, disk space and launch time with the added code before deciding.

### Relayed Git LFS

Consider relaying Git LFS transfers, which bypass Git's own transfer protocol
and go to a separate LFS server. A forwarded LFS transfer agent would need
`git-lfs` on the host and the same destination rules as the Git relay.

## Developer experience

### A shorter starter configuration

Consider whether `jailbox init` would be easier to use if it showed only common settings and pointed to the full configuration reference. Compare the benefit for a first launch with the convenience of having every option and default visible in `jailbox.conf`. Keep this question separate from which settings the product supports.

### Repeated checks when reopening a healthy sandbox

Start everyday performance work here. In CI, `jailcore up` takes about 1.5 to 1.7 seconds on a healthy running sandbox, before the frontend calls `connection-info`. The CI tests make Podman calls slower than users see, so measure on a normal installation first. Begin with the connection that waits for SSH even when the container was already running.

Measure how much time session checks take before and after `up` updates a running sandbox and during the subsequent `connection-info` call. Compare editor and headless launches. Only combine checks if measurements show a worthwhile saving and the checked state cannot have changed. Preserve independent attachment validation and recheck anything affected by a mutation.

### Everyday performance

Defer formal benchmarks until usage reveals a bottleneck. Start with
short, repeatable measurements of first launch with cached images, healthy
reuse, review of a small commit, and stop followed by relaunch. Record the
machine and project context before comparing results.

### Consolidated diagnostics

After the Go migration, reconsider a human-facing `jailbox doctor` command
if the troubleshooting checklist leaves common failures hard to diagnose.
Reuse existing prerequisite, configuration and readiness checks. Distinguish
editor-only requirements from blockers for terminal use.

### Speed up history checks

Before publishing work, jailbox starts one Git process for each new commit, or one per parent for a merge. After plan 17.1.2, measure long branches again. If the delay is noticeable, check many commits in one `git diff-tree --stdin` process. This code enforces the publication rules, so any change needs tests for merges, empty commits, unusual filenames and incomplete output.

### Contact the Git server less often

Each relay transfer fetches from the host remote and then connects again to read its default branch. Measure the delay with a real remote. Listing branches and tags first could avoid the fetch when nothing changed, but a changed remote would need at least as many connections as today. Preserve recovery of a damaged mirror, removal of deleted branches and the separate check of a different push address.

### Cost of checking history on approval

Approving a review rereads every file version in the reviewed commit's history to detect damage on disk, so the cost grows with the project. Measure it on a large repository. Checking only that every object is present would be faster but would miss damaged contents, which `docs/automation.md` promises to catch. If the cost matters, first look for a cheaper check that keeps the promise.

### Faster first review

The first review and the first `git fetch jailbox` each copy much of the project's history through Git again. After plan 17.1.1, measure both on a large repository. If the delay matters, consider its direct copy for review storage. Copy only commits that passed the checks into the storage served to the host, and keep verifying contents on approval.

### Relay disk usage

Measure space used by the sandbox clone, each remote mirror and review
storage relative to the host checkout. Sample representative projects with
one and multiple remotes after launch, repeated transfers and reviews, and
ordinary maintenance. Distinguish working files from Git history and
report filesystem sharing where measurable.

Use the results to decide whether storage reporting, quotas or targeted
cache cleanup are worthwhile. If duplicated history is costly, investigate
filesystem-level sharing that preserves independent repositories, trust
boundaries and recovery. Preserve unpublished work and pending reviews.

### Named-volume relay clone storage

Consider storing each relay clone in a Podman named volume instead of a
bind-mounted host directory, for faster file access and working change
notifications on macOS. Start by measuring jailbox itself on macOS (Git
status, branch switching, small-file work and editor file watching) and
record the Podman machine VM type. Also measure the 10.7 permission passes,
which walk the clone's files at launch and after Git operations and may be
slow across macOS file sharing. Consider it together with
`12-go-vm-frontend-plan.md`, which keeps volumes on a native Linux guest disk.

Third-party evidence only: a [Podman benchmark](https://www.maborak.com/blog/docker-desktop-colima-podman-mac)
on an M4 Max with Podman 6.1.4 (`applehv`, five rounds) reported medians of
9.47 s vs 0.70 s for Git status on 34,289 files, 4.26 s vs 0.17 s for
reading 20,000 small files and 11.53 s vs 1.22 s for extracting them (bind
mount vs volume). [Podman issue #22343](https://github.com/podman-container-tools/podman/issues/22343)
reports missing file notifications across macOS sharing with `applehv`;
Podman documents `libkrun` as the macOS default since 6.0.0, which is
unmeasured. Native Linux has no sharing boundary to avoid.

Costs: clone loss when a volume is deleted or a VM is reset, lifecycle,
recovery and `status` inventory changes, matrix coverage, and migration of
released bind-mounted clones. Keep trusted inputs, host repositories and
credentials outside the volume, and never run host Git in it.

### Download editor backends on the host

When [Open Remote SSH PR #427](https://github.com/jeanp413/open-remote-ssh/pull/427) merges, check which release includes the Alpine fix. With that release, test whether VS Code and VSCodium can download their backends on the host and connect to fresh sandboxes across the supported image matrix without adding download domains to the sandbox allowlist. The earlier VSCodium experiment needed OpenSSH's built-in SFTP and selected the wrong archive on Alpine. It did not verify full desktop attachment.

If both editors work with their native settings, revisit the automatic allowlist additions and the launch mode remembered for `shell` and `exec` in 11.1. Shelve the change if it requires a custom downloader, extension patches or distribution-specific URL templates.

### Repository-owned editor configuration and extensions

Consider how projects can declare and retain settings and extensions through editor-native files committed to the repository. Cover both editors, local and remote extensions, workspace trust, version selection and bootstrap networking. Plan 11.1 owns preservation of developer preferences in the isolated profile and the settings jailbox needs to connect.

### Development image compatibility

After v0.6.0, investigate compatibility issues when they block real project work. Reproduce the failing task and try a development stage, a separately built image or the tool's own settings first. Document verified fixes or explain the restriction in `docs/image-compatibility.md`. Propose a separate plan only when the remaining burden on developers justifies maintaining a jailbox change. The [image compatibility survey](research/image-compatibility-survey.md) records the original evidence and estimates.

### Alpine editor dependency experiment

After the current security and diagnostic fixes are verified, manually compare
the supported Alpine editor workload with and without `webkit2gtk-4.1`. Hold
editor/REH versions and the remaining image inputs fixed; verify fresh server
bootstrap, remote attachment, native modules, and task execution, then compare
image size. Its removal is not authorized by an assumption that it is unused;
retain the dependency until the experiment establishes compatibility.

### Refresh development images automatically

Jailbox uses a local copy of `DEV_IMAGE` when it has one, and developers pull newer versions themselves. Consider checking for a newer image when creating a sandbox. It would need to report when a tag moved, keep working offline and with images that exist only on the host, build from the exact image it resolved, and leave running or resumed sandboxes alone. A digest in `DEV_IMAGE` already gives reproducible input.

### Broader Podman and host coverage

Plan 16 sets and tests a minimum Podman version. Consider scheduled tests with the newest Podman, whose default networking changed in 5.0. Add other host configurations only for explicit support goals, weighing test-host availability and upkeep. Container distribution tests do not establish host networking, filesystem or engine compatibility.

Keep regression tests for known differences in inspection output, such as network names versus hashes in `NetworkID`. Prefer accepting verified forms over checking version strings, and reject unknown values.

### VS Code server cache reuse

The [timing comparison](research/test-efficiency.md) for 10.9.7 in `plans/archive/` found that VS Code failed to save its remote server cache in all four runs, including three before the test changes. Fresh installation still worked. VSCodium reused its cache. Check recent editor logs for successful capture and reuse on Fedora and filtered Debian. If misses persist, investigate the capture failure separately from attachment and preserve the fresh installation fallback.

### Cost of building the minimum supported Git in CI

Plan 11.5.1.6 in `plans/archive/` kept fresh builds of the oldest supported Git. After plan 13, check how much time those builds take on the slowest CI path and across all workers. Compare that cost with transferring and verifying a cached build for matching runner and build inputs. Keep the tests themselves fresh.

### Run Go tests beside the Python suites

After plan 17.1, try running the Go tests at the same time as the Python suites in `tests/run dev`. In single runs on a machine with 16 processors, this took 77 seconds instead of 126. Limited to two processors, one of two runs failed because a terminal test timed out.

Do this only in the dev check and only with room for at least eight workers. Smaller machines keep today's order. Reserve two worker slots for Go and limit it with `-p=2` and `GOMAXPROCS=2`. Keep the tagged fault test and the exclusive suites separate, and preserve separate logs, cancellation and failure reporting. Keep the change only if repeated runs, including some with exactly eight workers, save at least 20 seconds without timing failures or memory pressure.

### Run image session tests in parallel

The runtime gate runs seven independent image sessions one after another. Try them once in the existing worker pool and compare elapsed and total worker time, since image builds and downloads may compete for the same machine. Register their containers and images for cleanup after an interrupted run as part of that change.

### Test-log pruning

`testlog/` accumulates one directory per recorded run without bound. Consider
age- or count-based pruning in the run-metadata helper that keeps recent runs
and never touches anything outside `testlog/`.

### Shell completion

Consider a Bash completion script for the command and flag set, installed and
removed by `src/install.sh`. Reassess after the 03.2 command surface lands, and
generate the completion list from `src/internal/configapi/`.

### README terminal recording

The README carries a TODO for a launch recording. Consider a checked-in vhs
tape script that reproduces the recording deterministically, so the GIF can
be regenerated in one command as the CLI evolves.
