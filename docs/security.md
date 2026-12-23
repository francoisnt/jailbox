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
  the container, which host command forwarding uses)
- Optional egress control: when `EGRESS_ALLOW` is set, the container is
  placed on an internal-only network with no direct external route and no
  DNS; an unprivileged tinyproxy sidecar is the only outbound gateway,
  accepts clients from the internal network only, and enforces the domain
  allowlist for HTTP/HTTPS

## Important realities
- The container maps your **host UID/GID** to its own non-root `jailbox`
  account, so it can edit project files and new files remain owned by you
- Launch and attachment refuse projects that equal or contain the host home
  directory or jailbox runtime-state directory. Normal projects beneath the
  home directory remain supported.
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
  input validation remains unchanged. External links do not introduce host mounts.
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
  your own Podman authority. Neither a name nor a label can authenticate a
  resource against a host process that already holds that authority, so these
  commands are not a guard against other host-side processes. What jailbox
  does guarantee is that the sandbox never holds that authority: no
  container-engine socket is mounted into it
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
- Egress enforcement is proxy-mediated (HTTP/HTTPS domain filter), not
  packet-level: tinyproxy only filters traffic that passes through it and
  cannot inspect TLS payload; allowed endpoints can still receive exfiltrated
  data; this is not equivalent to a firewall, VM network isolation, or
  kernel-enforced packet filtering
- In filtered mode, the effective allowlist depends on the launch command:
  bare `jailbox` includes the discovered editor's bootstrap hosts, while
  `jailbox up` does not. In particular, VSCodium adds `github.com` and
  `githubusercontent.com` to a bare-launch sandbox

jailbox focuses on reducing accidental host exposure and limiting common
container escape vectors, not defending against a determined kernel- or
runtime-level attacker. It provides much better defaults than running agents
directly on the host or in privileged containers, but it is **not** a full
sandbox.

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

Before sending credentials, check the startup files used by the sandbox's
[noninteractive SSH shell](automation.md#connection-metadata-and-local-validation)
and the setup script's interpreter. These files can read the input before
the setup script does. Keep them from reading stdin or writing stdout.

Keep secrets out of both scripts' diagnostics and the setup script's stdout.
Any credentials installed by setup or cached by its tools belong to the
sandbox home and follow its retention policy.

## Host permissions

The [file launch prompts](development.md#host-permissions) cover the
provider and recipient together, forwarding rules, repository Git programs
and direct pushes. A machine caller takes responsibility for those decisions.
Core checks both private setup copies before running the provider. The
forwarder uses the captured policy. Neither check covers arbitrary code,
interpreters or data loaded by these programs.

Grants are private to the host user (directory mode `0700`, file mode
`0600`). With `GIT_RELAY_PROJECT_CONFIG=true`, saved Git program and
direct push grants include a fingerprint of all host Git connection
settings the relay replays. These settings can contain credentials in
Git configuration, including URL rewrite rules and HTTP headers. The
fingerprint can let someone with the grant and knowledge of the other
settings test password guesses. Prefer an SSH agent or credential helper.

If a resolved push destination contains credentials or jailbox cannot
tell, it asks on every human launch or reuse and saves neither the direct
push grant nor a fingerprint of that destination. The separate Git
programs grant still covers the settings that produced the address.
The relay keeps remote URLs and exact launch checks in the private host
part of the SSH generation. `jailbox stop` removes that session data.
Stopping the container with Podman alone keeps the session available
for resume.

## Host command forwarding

Forwarding is available only with the Git relay inactive. Launch and validation
refuse a nonempty policy with an active relay. General forwarding is off until
you set `HOST_COMMAND_POLICY` in the launch
configuration. Review both that configuration and the selected policy file
before launch, especially if an earlier sandbox could write either file.
Core keeps a private snapshot on the host and applies automatic review
protection to the selected path. Edits take effect after `jailbox stop` and a fresh launch.

Any sandbox process that reaches the forwarding socket can request the
invocations listed in the policy. The host checks every request against the
snapshot. Approved commands run with your host permissions and launch
environment. Their filesystem and network access can bypass writable,
read-only, hidden-path, and egress rules that apply inside the container.
Jailbox refuses host execution from working directories covered by
`HIDDEN_PATHS`. Unmatched requests and calls from hidden directories can run
locally inside the sandbox, without additional host authority, unless fallback
is disabled. Other failures and host command exits never trigger local retry.
The host adds literal policy insertions to approved invocations. These are not
guaranteed protections: a permitted later argument may override an insertion,
and options before a subcommand select a shorter header.
Argument patterns limit spelling. Approved programs can still use path
arguments to reach hidden files, follow symlinks, traverse parent directories,
load configuration and plugins, and use host credentials or network services.

Jailbox resolves each executable on the host and rejects paths inside the
project or a container-writable mount. Forwarding also requires jailbox's
installation and runtime programs to live outside those locations.
Review any code the program loads separately, including the interpreter named
by a script's first line and helpers, hooks, and plugins under the project
tree. Another host process with write access can replace an executable at its
retained path.

The service uses a dedicated connection authenticated with the sandbox's
pinned SSH host key. On disconnect it retries against the original container
ID with the same credentials and policy. Automatic retries end when Podman
confirms the container has stopped or is absent. Reconnection never starts a
container. Stopping revokes the endpoint and terminates active
foreground command groups while the service is alive. If the connection
breaks, a command may have completed some or all of its effects. Jailbox
reports interruption and never retries the command. Forwarded SIGINT, SIGTERM
and SIGHUP reach the host program's process group. Policy-match logging is
opt-in and stores original command arguments in private host state: these may
contain credentials. The log also contains sandbox-controlled text, such as
working-directory names, which spreadsheet applications may interpret as
formulas. Abrupt service death or
programs that detach can leave host processes running.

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

- The sandbox can read everything the host repository held when the clone was
  created, and every host remote's branches through the relay, with no
  separation between remotes.
- Relayed transfers run on the host with its network access, separately from
  the sandbox's HTTP(S) filtering policy.
- Sandbox requests select only a fetch or push and either a host-defined
  remote or the separate `jailbox-check` endpoint. They cannot choose host commands, arguments, repositories, hooks or
  configuration, and are never retried in the sandbox. The relay refuses custom
  `HOST_COMMAND_POLICY` altogether.
- A stopped relay-only container may resume only after retiring its previous
  forwarding service and draining its transfers. Retired workers cannot start
  new transfers. A running relay uses the same reconnection and live readiness
  checks as host command forwarding. Interrupted transfers are never replayed,
  and a push without destination confirmation reports an unknown outcome for
  the affected refs.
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
  `direct` lets the sandbox publish under your identity, subject to the
  remote's own permissions and branch protection.
- `jailbox review` reads host-owned, checked Git objects and displays
  candidate filenames and contents as data. Git rendering disables external
  diff and text conversion programs and escapes terminal controls. Only an
  explicit viewer request opens a private directory comparison. It uses
  system and global Git difftool settings and caller `GIT_CONFIG_*` settings
  from outside the checkout. The frontend runs Git in private temporary
  storage, isolated from repository-local and worktree configuration.
  Candidate paths are checked before Git writes them, and symlink contents
  are shown in regular files. Choose a viewer that handles unapproved input
  as data.
- Approval records the commit and parent comparisons the host accepted
  under the effective path policy. The record lives in host-private jailbox
  state beyond the sandbox's mounts and outside any repository a fetch
  updates. A matching approval can permit review-required changes through the
  review remote, an explicit check or a direct push. Each other commit still
  needs its own trust or approval under those rules. A changed path policy
  invalidates the match. The approval itself leaves host Git state in place.
- The review remote checks branches on every fetch, including the last
  branch snapshot when the sandbox is stopped. It withholds an entire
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
  upstream servers. Relaunch discards copies whose effective addresses change.
  For a sensitive or uncertain fetch or push address, the retained copy
  carries a random ID. Only the active session can match it to the address,
  so a fresh launch requires a new fetch before trusting that remote again.
  Unchecked uploads and review refs never establish trusted history.
- The check remote publishes nothing. It uses a private upload store, separate
  from the repository serving checked review branches. It can acknowledge
  a commit from a relay copy or an object previously uploaded for a check or review, by
  ID. It does not list refs, confirm host-only objects, or offer downloads.
  Git 2.54 or newer runs this check before a commit. It sees the staged
  content as it exists when the hook runs. The hook permits an approval-only
  refusal and blocks prohibited changes and inspection failures. Later
  project hooks can change the staged content, and `--no-verify` bypasses
  the hook. Publication checks still apply.
- Check uploads and inspection have per-operation limits. Unreferenced relay
  objects become eligible for cleanup after two days. Reachable history
  remains in use, and these limits do not cap total disk use.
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
  metadata shared by the worktrees. Even with `GIT_RELAY_PROJECT_CONFIG=false`,
  another sandbox can use that access to change the Git name and email
  copied when jailbox creates a container with the relay.
  Review also refuses worktrees inside the project's relay state, including
  its sandbox clone.
  With `GIT_RELAY=off` the sandbox can write the host `.git`, so host Git in the
  project can run programs the sandbox planted. Protecting `.git/hooks` and
  `.git/config` with `READONLY_PATHS` mitigates accidents only. Host `.git`
  changes from earlier `off` sessions can still run during host-side
  transfers: check `.git/hooks` and `.git/config` once when switching from
  `off`.

## Network enforcement

**How egress enforcement works:** When `EGRESS_ALLOW` is set, jailbox places
the container on an internal-only Podman network — created with no external
route and no DNS service. A tinyproxy sidecar is attached to both that
internal network and a separate external-facing network, and acts as the sole
outbound gateway at a fixed internal IP. Applications that ignore
`HTTP_PROXY`/`HTTPS_PROXY` cannot reach the public internet directly: the
internal network has no gateway, so outbound connections fail at the network
level regardless of proxy cooperation. tinyproxy enforces the domain
allowlist for all HTTP and HTTPS traffic that passes through it, and
restricts HTTPS CONNECT tunnels to port 443.

Without `EGRESS_ALLOW`, the container runs on a standard Podman network with
unrestricted outbound internet access.

## Reporting a vulnerability

Report suspected vulnerabilities privately through
[GitHub's vulnerability reporting form](https://github.com/francoisnt/jailbox/security/advisories/new),
not in public issues. Security fixes are made to the latest published release only.
