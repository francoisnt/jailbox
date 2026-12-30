# Security guide

[Home](../README.md) · [Development](development.md) · [Automation](automation.md) · [Security](security.md)

jailbox reduces the access that code in your development container has to your
host. Its protections apply to both the development workflow and the automation
interface. Sandbox project files remain writable and outbound access
unrestricted by default; choose additional restrictions to match your work.

- [Protections](#what-jailbox-does-well)
- [Limits and path policy](#important-realities)
- [Home setup and host input](#home-setup-and-host-input)
- [Git relay](#git-relay)
- [Network enforcement](#network-enforcement)
- [Reporting a vulnerability](#reporting-a-vulnerability)

## What jailbox does well
- Read-only root filesystem
- Zero capabilities + no-new-privileges
- Rootless Podman containers (`--userns=keep-id`)
- Fresh client and server SSH key pairs per container, with strict pinned host-key checking
- No container runtime sockets mounted
- Independent Git clone by default for Git projects, with host-side review of
  committed work and no upstream publication through the relay in hold mode
- Strict sshd configuration (key auth only, local TCP forwarding only, no TCP
  listeners opened inside the container, agent and X11 forwarding explicitly
  disabled in client and server policy; the host may place Unix sockets in
  the container, which the Git relay uses)
- Optional egress control: when `EGRESS_ALLOW` is set, the container is
  placed on an internal-only network with no direct external route and no
  DNS; an unprivileged tinyproxy sidecar is the only outbound gateway,
  listens only on its internal address and enforces the hostname
  allowlist for HTTP/HTTPS

## Important realities
- The container maps your **host UID/GID** to its own non-root `jailbox`
  account, so it can edit project files and new files remain owned by you
- Launch and attachment refuse projects that equal or contain the host home
  directory or jailbox runtime-state directory. The check compares existing
  directories by identity, including ancestors of state that has yet to
  be created. Private Git inspection files must be outside the checkout.
  Normal projects beneath the home directory remain supported.
- Project access and publication follow the authoritative
  [path-policy reference](path-policy.md). With the relay, the whole clone is
  mounted writable. Advisory permissions help prevent accidental edits.
  File owners and some tools can override them, and Git can replace files.
  The relay alone enforces publication. Without the relay, project mounts
  enforce read-only rules.
- Launch configuration and selected inputs always come from the trusted host
  checkout, not writable clone files. The selected home setup script runs
  from a separate read-only runtime location.
- Without the relay, unsupported masking fails creation without retrying
  with weaker protection. Project mounts
  use private propagation.
- Native masking hides original contents and prevents their modification through
  the masked path. Filenames can remain visible. Reads or directory listings may
  succeed with empty results, and file writes may succeed while discarding data;
  the original host content stays unchanged. The sandbox cannot delete or replace
  the mask. Other hardlinks and copies remain readable. Changed hidden policy
  requires explicit `stop`/`up` recovery, like other configuration changes.
- Masks apply only at runtime. Containerfiles can read or copy hidden paths from
  `DEV_BUILD_CONTEXT` during image builds. Keep secrets outside the build context
  or exclude them with container ignore files. jailbox does not edit ignore files
  or remove secrets from images, caches, Git history, logs, or existing copies.
- With the Git relay enabled, untracked host files are not copied into the clone.
  Hidden paths reserve publication names, not runtime masks. Both Git modes
  refuse launch or validation when hidden paths are not ignored and untracked;
  see the [path-policy reference](path-policy.md#requirements-for-every-configured-path).
  This does not remove previously tracked content from history, remotes,
  retained clones or other copies. Hidden-path validation uses read-only Git
  queries without running configured programs. Without the relay, the
  sandbox can alter Git metadata, including which commits appear to exist.
  A commit ID can help detect accidental checkout replacement, but cannot
  establish repository integrity. Any project reuse check must read only
  local Git data, without running configured programs or fetching objects.
- Changing path policy requires explicit stop and relaunch. Configuration
  digests include the original declared order and repetitions, even when
  effective mounts and publication rules are unchanged. Machine callers
  reproducing file-driven launches must include their protection anchors.
- Symlinks inside configured directories are not scanned and do not propagate
  policy. Making `src` read-only does not protect a writable destination reached
  through `src/link`; configure that destination separately. Intermediate link
  directories receive no automatic protection. Broken, cyclic, external, and
  project-root links inside directories do not block launch or attachment, and
  creating or retargeting them alone does not require recreation. Explicit
  configured paths still cannot contain symlink components, and trusted build
  inputs are validated separately. External links do not introduce host mounts.
  Hidden directories do not hide linked destinations elsewhere; a link to a
  masked pathname still encounters the mask.
- Protection is pathname-based: pre-existing writable hard-link aliases can
  still modify the same inode.
- Read-only overlays protect integrity, not secrecy: code in the sandbox can
  still read their contents.
- Paths are validated before launch and rechecked while mount arguments are
  assembled, but host-side filesystem races before Podman resolves each bind
  source are not eliminated.
- The AI (or any code running in the container) can still exfiltrate or
  destroy project contents
- You still share the kernel and container runtime trust boundary
- Persistent home contents are sandbox-controlled state retained across policy
  and version changes. They are not integrity-checked; use an ephemeral home
  when each new container generation should start with fresh home contents
- `stop`, `reset` and `--clean` delete the project's exact derived Podman names using
  your own Podman authority, whatever created them. The sandbox never holds
  that authority: no container-engine socket is mounted into it
- Without `EGRESS_ALLOW`, the container has unrestricted outbound internet
  access
- The editor can open ports on your host. With automatic port forwarding on,
  it opens a port on your host's `127.0.0.1` for each port a sandbox program
  listens on, which can take a fixed port that a host tool expects. The
  generated editor profile sets `remote.autoForwardPorts` to `false`, but this
  is only a default: remote settings in the sandbox home and workspace
  settings such as `.vscode/settings.json` take priority. Sandbox code can
  always write the remote settings, and can write workspace settings wherever
  the project's path policy leaves them writable. When a project reopens, the editor can also restore ports
  forwarded earlier in that project. Check the editor's Ports view to see
  which ports are open
- Host services listening on `0.0.0.0` (local dev servers, LLM runtimes,
  databases) remain reachable from the container through the Podman bridge
  gateway IP — even in egress mode, since the internal network's bridge
  interface still exists on the host. Bind sensitive host services to
  `127.0.0.1` if the container must not reach them
- [Network filtering](#network-enforcement) checks the requested hostname.
  Any program can send data to allowed services, including the
  [editor download hosts](development.md#outbound-hosts) added on editor launch.

jailbox focuses on reducing accidental host exposure and limiting common
container escape vectors, not defending against a determined kernel- or
runtime-level attacker. It provides much better defaults than running agents
directly on the host or in privileged containers, but it is **not** a full
sandbox.

Startup and Git administration use the same unprivileged
account as your commands with a separate environment. They still depend on
the image's tools and share files with your programs. This prevents accidental
interference. Code running as that user can change those files or interfere
with checks. SSH runs the account shell before a remote command, including
jailbox's session checks.

## Home setup and host input

`HOME_SETUP_SCRIPT` runs inside the sandbox. The optional
`SETUP_INPUT_SCRIPT` runs on the host with your permissions and host
environment. Review it before selecting or changing it. It may have been
writable by an earlier sandbox. Jailbox runs a private copy of the selected
provider from the project root, so use that working directory to locate
project files. Commands and other project files the provider uses can still
be writable by the sandbox. Review and protect those dependencies, including
files used indirectly by tools the provider runs.
Keep provider work in the foreground so jailbox can cancel it on interruption.
Detached processes can outlive jailbox.

Jailbox waits for the provider to succeed and sends its stdout byte for byte
over authenticated SSH. The host environment and secret-manager session
credentials stay on the host unless your provider explicitly includes them
in its output. Jailbox does not log, hash, or retain the payload.

Review [inherited image settings and session precedence](image-compatibility.md#session-environment), especially startup files and preloaded libraries. Before sending credentials, check the startup files used by the sandbox's
[noninteractive SSH shell](automation.md#connection-metadata-and-local-validation)
and the setup script's interpreter. These files can read the input before
the setup script does. Keep them from reading stdin or writing stdout.

Keep secrets out of both scripts' diagnostics and the setup script's stdout.
Any credentials installed by setup or cached by its tools belong to the
sandbox home and follow its retention policy.

## Host permissions

The [file launch prompts](development.md#host-permissions) cover the
setup provider and recipient together, mounting the original Git checkout, repository Git programs and direct pushes. A machine caller takes responsibility for those decisions.
Core checks both private setup copies before running the provider. This
check does not cover other code,
interpreters or data loaded by these programs.

With the relay off, edits can immediately change host files and writable Git metadata. A mount grant follows the physical project path across stops and changes to writable paths. Core checks the approved project and workspace type before giving access and applies the current path policy. Successful human reset or full cleanup revokes stored grants. Machine cleanup does not. SSH disables agent forwarding independently of the isolated editor profile. Personal proxy settings cannot create a direct network route.

Grants are private to the host user (directory mode `0700`, file mode
`0600`). With `GIT_RELAY_PROJECT_CONFIG=true`, saved Git program and
direct push grants include a fingerprint of all host Git connection
settings the relay replays. These settings can contain credentials in
Git configuration, including URL rewrite rules and HTTP headers. The
fingerprint can let someone with the grant and knowledge of the other
settings test password guesses. Prefer an SSH agent or credential helper.

With `GIT_RELAY_PROJECT_CONFIG=true`, a fetch address can select a host
helper, including after Git rewrites the URL. Reusing an active launch checks
remote addresses for changes. After `jailbox stop`, a fresh launch can
reuse the programs grant even if a changed fetch address selects a different
helper. Review fetch addresses as well as the settings above. Direct pushes
require separate consent.

If a resolved push destination contains credentials or jailbox cannot
tell, it asks on every human launch or reuse and saves neither the direct
push grant nor a fingerprint of that destination. The separate Git
programs grant still covers the settings that produced the address.
The relay keeps remote URLs and exact launch checks in the private host
part of the SSH generation. `jailbox stop` removes that session data.
Stopping the container with Podman alone keeps the session available
for resume.

## Git relay

With `GIT_RELAY=hold` (default) or `direct` in a Git project, the sandbox works
in a clone in jailbox state. Host Git never runs in a directory the sandbox can
write. Launch can read the host history to create the clone and seed relay
copies. Local history checks do not run project-configured programs.
Review first refreshes mirrors. These fetches can run programs selected by
the repository's Git settings under the authority of the original launch,
including a trusted machine launch. No second prompt protects review.
Core checks the actual settings it replays against the launch snapshot
and pins direct pushes to the full resolved address, including any embedded
credentials. With
`GIT_RELAY_PROJECT_CONFIG=true`, upstream Git uses the host checkout as the
working directory while transferring objects and refs in its private relay
copy.

- A new clone receives the current branch, all tags and the unambiguous
  tracking branches of served remotes. Tags and remote branches can carry
  other history, including unpublished files. Work reachable only through
  another local branch is excluded. Existing clones keep their contents.
  The sandbox can read every served remote's branches through the relay,
  with no separation between remotes.
- Relayed transfers run on the host with its network access, separately from
  the sandbox's HTTP(S) filtering policy.
- Only an active relay opens a reverse Unix socket over a dedicated SSH
  connection. Any sandbox process can send readiness probes or request
  a Git transfer for a host-defined remote or the `jailbox-check` endpoint.
  The host controls which programs, repositories and settings those requests use.
- A sandbox request can read host checkout history for `jailbox-check`.
  With `GIT_RELAY_PROJECT_CONFIG=true`, the relay also compares the selected
  remote's connection and authentication settings with those allowed at launch.
  These inspections leave the checkout unchanged and run no configured programs
  or hooks. They never contact a remote, even to fetch missing objects.
  A failed inspection stops the request. A separately authorized transfer can
  contact its remote and use the permitted credentials and helpers.
- The relay checks the installation and SSH helper against the project tree
  and writable mounts. It also checks the host Git path against writable mounts.
- If the connection drops, the service reconnects to the original container
  ID with the same credentials, pinned host key and policy. It stops retrying
  when Podman confirms the container has stopped or is absent. Attachment
  requires a live response from the relay for this container.
- Before resuming a stopped container, jailbox retires its previous service
  and waits for transfers to finish. Retired workers cannot start new transfers.
  Interrupted transfers are never replayed. A push without destination
  confirmation reports an unknown outcome for the affected refs.
- Upstream operations use your credentials, but never expose them or
  authentication sockets to the sandbox. Host Git output, which can contain the
  remote address and credentials embedded in it, never reaches the sandbox or
  logs. The sandbox receives each ref's result; a reason supplied by an HTTP(S),
  SSH or `git://` destination may itself mention the repository address. A
  remote server disclosing credentials it received is outside this protection.
- By default, only HTTP(S), SSH, `git://` and local addresses are used, after
  your user-level rewriting. `GIT_RELAY_PROJECT_CONFIG=true` also applies the
  host repository's connection and authentication settings and runs commands
  they name, such as credential helpers, with your permissions. Hooks always
  come from jailbox.
- The relay checks all commits new to the destination repository. A merge can
  carry protected changes already in that history when one complete
  comparison to a parent passes the [publication rules](path-policy.md#publication).
  Each earlier new commit still has to pass its own check.
  Code the sandbox writes can run in CI or on your host after you integrate it.
  Set up branch protection on the server before enabling `direct`. The
  sandbox can rewrite history on any branch the server lets you rewrite.
  Its pushes carry your rights, including any right to bypass protection.
- `jailbox review` reads host-owned, checked Git objects and displays
  candidate filenames and contents as data. Git rendering disables external
  diff and text conversion programs and escapes terminal controls. Only an
  explicit viewer request opens a private directory comparison. It uses
  system and global Git difftool settings and caller `GIT_CONFIG_*` settings
  from outside the checkout. The frontend runs Git in private temporary
  storage, isolated from repository-local and worktree configuration.
  Candidate paths are checked before Git writes them, and symlink contents
  are shown in regular files. Choose a viewer that handles unapproved input
  as data. If cleanup fails, check and remove the private directory named
  in the warning. A recorded approval remains in force.
- Approval records the commit and parent comparisons the host accepted
  under the effective path policy. The record lives in host-private jailbox
  state beyond the sandbox's mounts and outside any repository a fetch
  updates. A matching approval can permit review-required changes through the
  review remote, an explicit check or a direct push. Each other commit still
  needs its own trust or approval under those rules. A changed path policy
  invalidates the match. The approval itself leaves host Git state in place.
- A direct mount can leave changed Git settings and hooks behind even after stop. Cleanup first removes the development container or verifies absence. Uninstall leaves it running. Before removing a review remote, both commands check Podman mounts for write access to the checkout and shared Git directory. They skip removal on uncertain inspection, disable hook files and the filesystem monitor for removal, and skip repositories with hooks defined in Git configuration or repository-level includes that can load settings from outside the checked paths. Inspect the checkout before [manual removal](development.md#uninstalling).
- The review remote checks branches on every fetch, including the last
  complete branch snapshot when the sandbox is stopped. An interrupted
  sandbox refresh blocks stopped fetches until a live refresh succeeds.
  The relay withholds an entire
  failing branch. This keeps ordinary fetches and merges from delivering
  refused work by branch. The host user can still request previously stored
  objects by ID. A tracking ref retained from an earlier fetch can be pruned.
  After approval, the separately confirmed integration uses ordinary host
  Git and can run its hooks.
- Pending reviews keep checked objects in private storage. A later
  preparation expires pending reviews older than seven days. Retention refs
  do not establish trusted history and the review remote never advertises
  them. Approval records survive pending-review and relay-cache recovery
  and have no expiry. Unreadable records grant no approval.
  `jailbox --clean` removes both pending and approved records.
- Host review and `jailbox-check` trust history in the host repository and
  the last completed refresh of each relay copy. A check does not contact
  upstream servers. Unchecked uploads and review refs never establish
  trusted history.
- The relay starts empty for a known change to a remote's effective fetch
  or push address. The private session remembers the addresses even if the
  first fetch fails. After stop, only a completed copy retains an address
  ID. Older copies without a record of the ID type are rebuilt. If Git
  cannot read an address at launch, the relay keeps the download but
  deletes the completion record. It can no longer detect a change from
  that address, even for ordinary URLs.
- If either address might contain credentials, the ID is random. When both
  launches use random IDs, the relay cannot compare addresses. It keeps
  the download but withdraws trust. Without a completed copy there is no
  previous address to compare across launches, even for ordinary URLs.
  In either case, the new server may see old commit IDs during negotiation,
  but receives no file contents from that fetch. Before the sandbox can use
  the copy, the relay fetches successfully and isolates the history reachable
  from the current server's branches and tags.
- On launch, reuse and resume, jailbox checks the developer's Git once over
  noninteractive SSH after any home setup. It compares the checkout and
  each managed remote's first fetch URL and all push URLs with the expected
  destinations without contacting them. A mismatch, failure or timeout warns
  and allows launch. When creating a container, jailbox refuses to replace
  someone else's `jailbox-check` definition in the clone's own `.git/config`.
  Reuse and resume leave the definition intact and warn if it redirects Git.
  Setup runs before the warning. Interactive login files, branch changes
  and later settings can redirect a manual push without a warning. Even in
  `hold`, the sandbox can publish to destinations it can reach independently
  with its own credentials. The relay controls only requests it receives.
- The relay's check endpoint publishes nothing. It uses a private upload store, separate
  from the repository serving checked review branches. It can acknowledge
  commits from completed remote copies, history already in the initial
  sandbox clone and objects the sandbox supplied for a check or review,
  by ID. An initial mirror can contain history from other remotes.
  Until a successful fetch isolates that server’s history, the relay
  excludes the mirror from transfers, checks and reviews. Git can stop checking connectivity
  at incoming branches even after a partial refresh. This gives those
  commits no trust for publication. The endpoint does not list refs,
  confirm host-only objects or offer downloads.
  On Git 2.54 or newer, jailbox normally installs a pre-commit hook pinned to this endpoint. If your settings already use its name, jailbox warns and skips that hook. It sees the staged
  content as it exists when the hook runs. The hook permits an approval-only
  refusal and blocks prohibited changes and inspection failures. Later
  project hooks can change the staged content, and `--no-verify` bypasses
  the hook. Publication checks still apply.
- The relay limits check uploads and inspection work. Negotiating a check
  and receiving an upload each have a 90-second work limit, even if the
  client leaves its input open. Admission waits at most 10 seconds.
  Unreferenced relay objects become eligible for cleanup after two days.
  Reachable history remains in use, and these limits do not cap total disk use.
- A direct-mount launch publishes its new SSH generation before waiting for
  admitted review preparation and application to finish. The generation
  blocks new reviews before and while that sandbox uses the writable mount.
  Force-killing a review command's core process (for example, with
  `SIGKILL`) can release the relay lock while Git is still running, so wait
  for Git and its subprocesses to exit before launching that project
  without the relay.
  A sandbox running without the relay on another worktree of the same
  repository can change shared Git data and hooks, so review refuses if it
  finds one during its initial check. The check is a snapshot. It cannot
  detect a relay-off sandbox started in another worktree after the check.
  Relay transfers do not perform this sibling worktree check.
  `GIT_RELAY_PROJECT_CONFIG=true` is unsupported while another sandbox can
  modify the host repository's Git configuration, including through a linked
  worktree with `GIT_RELAY=off`. That direct mount can expose writable Git
  metadata shared by the worktrees.
  Review also refuses worktrees inside the project's relay state, including
  its sandbox clone.
  With `GIT_RELAY=off` the sandbox can write the host `.git`, so host Git in the
  project can run programs the sandbox planted. Protecting `.git/hooks` and
  `.git/config` with `READONLY_PATHS` mitigates accidents only. Host `.git`
  changes from earlier `off` sessions can still run during host-side
  transfers: check `.git/hooks` and `.git/config` once when switching from
  `off`.

## Network enforcement

With `EGRESS_ALLOW` set, the development container has only an internal
Podman network with no external route or DNS service. Ignoring the proxy
variables delivered to SSH sessions cannot give a program a direct internet
route. Jailbox leaves `~/.curlrc` and `~/.wgetrc` alone.
The tinyproxy sidecar also has an external network. It listens only
on its fixed internal address and accepts clients only from the internal subnet.

The proxy checks both the requested URL or tunnel target and the hostname
it will connect to against the [effective list](development.md#outbound-hosts).
These can differ when tinyproxy builds a URL from the HTTP `Host` header.
For plain HTTP, use an absolute URL with the port omitted (port 80).
Tinyproxy can turn a different port and a malformed path into the same text
as an explicit `:80`, so the filter refuses that form. For HTTPS, clients
request a CONNECT tunnel to `hostname:443`.

**Use exact names if the port matters.** With exact entries alone, plain HTTP
is limited to port 80. With a `*.` entry, a program can craft a `Host` header
that makes another port look like part of the URL path. If DNS answers for
that unusual name under the allowed domain, the program can reach another
port there. The destination still has to match the allowlist.

TLS stays end to end. The proxy cannot inspect encrypted traffic or verify
what protocol a program uses inside a tunnel. It does not pin the host's IP
address or control what an allowed service does. A service can receive
private data or fetch content on a program's behalf. Proxy logs can include
full plain HTTP URLs, including paths and query strings, and CONNECT targets.
Keep them private.

Without `EGRESS_ALLOW`, the container runs on a standard Podman network with
unrestricted outbound internet access.

## Reporting a vulnerability

Report suspected vulnerabilities privately through
[GitHub's vulnerability reporting form](https://github.com/francoisnt/jailbox/security/advisories/new),
not in public issues. Security fixes are made to the latest published release only.
