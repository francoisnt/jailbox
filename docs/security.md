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
- The sandbox's project files are mounted writable by default. With non-empty `WRITABLE_PATHS`,
  the project base is read-only and only the declared lanes are writable.
  Core automatically overlays the exact in-project Containerfile used for the
  build read-only, along with the selected home setup and host input scripts.
  File-driven launches
  also protect the default `jailbox.conf` and selected in-project config.
  Selecting an external config does not remove protection from the default.
- File-driven launch requires that default config even when an external config is selected.
  Keeping this anchor present and read-only prevents the sandbox from creating
  policy that a later bare launch would trust.
- Only additional paths explicitly listed in `READONLY_PATHS` receive
  read-only overlays. They must already exist as regular files or directories;
  missing paths are rejected and no stubs are created. Other project paths,
  including unused Containerfile candidates, follow the base or writable-lane
  policy unless explicitly configured otherwise.
- Writable lanes must be existing project-relative regular files or directories,
  without dot segments, colons, trailing slashes, or symlink components.
  Read-only and writable entries may nest: the most specific entry wins,
  with read-only winning an exact tie. Automatic Containerfile and frontend
  config-file protection remains read-only unless hidden. A hidden path
  overlapping either setup script fails validation. Overlaps are
  resolved silently, including writable declarations for automatically protected
  files. Every declared path is validated even if stronger policy suppresses it. Control
  characters cannot be represented by either configuration interface. Indexed
  environment members support literal commas; file configuration uses commas
  as separators.
- For example, `WRITABLE_PATHS=src,build` allows changes in those directories
  while other project paths stay read-only. A regular-file lane supports
  in-place writes, but its read-only parent prevents sibling temporary files
  and atomic replacement. List its parent directory if those operations are needed.
  `READONLY_PATHS=src,src/generated/policy` with `WRITABLE_PATHS=src/generated`
  allows writes under `src/generated` except its `policy` child; the rest of
  `src` stays read-only. Array order does not change this precedence. A nonempty
  writable list keeps the project base read-only even if every lane is suppressed.
- `HIDDEN_PATHS=secrets,private.key` masks those existing paths at runtime.
  Machine callers use indexed `JAILBOX_CONFIG_HIDDEN_PATHS_0`, `_1`, etc.; each
  indexed value is literal, including commas. Entries must be project-relative
  regular files or directories, with no symlink components, dot segments,
  colons, trailing slash, or distinct entries with overlapping hidden ancestors.
  Missing paths are rejected; masks do not reserve names.
- Hidden masks take precedence over protected read-only paths, writable lanes,
  and the project base. All paths are validated before launch; overlays at or
  below a hidden path are omitted. A selected Containerfile or frontend configuration file may
  be hidden after the host consumes it. Project mounts use private propagation.
  Unsupported masking fails creation without retrying with weaker protection.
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
- With the Git relay enabled, the sandbox works in its own clone, so it cannot
  write the host `.git`. Path policy applies to the clone; a hidden tracked
  file remains readable through Git history. See [Git relay](#git-relay).
- Changing writable policy requires explicit `jailbox stop` then `jailbox up`;
  existing resources refuse reuse or attachment under a different policy.
- Exact duplicates in read-only, writable, and hidden lists are accepted and
  produce no duplicate overlays or masks. Configuration digests still include
  entry order and repetitions, so changing them requires explicit stop/up even
  when effective access stays the same. File-driven commands append config-file
  protection anchors only when not already listed; machine callers reproducing
  that configuration must include any appended entries.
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
- `stop` and `--clean` delete the project's exact derived Podman names using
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

Jailbox waits for the provider to succeed and passes its stdout byte for byte
to setup over authenticated SSH. The host environment and secret-manager
session credentials stay on the host unless your provider explicitly includes
them in its output. Jailbox does not log, hash, or retain the payload. Both
scripts can print diagnostics, so keep secrets out of diagnostics and the
sandbox script's stdout. Any credentials installed by setup or cached by its
tools belong to the sandbox home and follow its retention policy.

## Host command forwarding

Forwarding is off until you set `HOST_COMMAND_POLICY` in the launch
configuration. Review both that configuration and the selected policy file
before launch, especially if an earlier sandbox could write either file.
Core mounts the selected file read-only and keeps a private snapshot on the
host. Edits take effect after `jailbox stop` and a fresh launch.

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
pinned SSH host key. Stopping revokes the endpoint and terminates active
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
write. It runs in the host repository only when you fetch from it, when launch
creates the clone or a relay copy of a remote, and, with `GIT_RELAY_PROJECT_CONFIG=true`,
as the working directory of upstream operations. Those transfers never read
or change the host repository's refs, objects or files.

- The sandbox can read everything the host repository held when the clone was
  created, and every host remote's branches through the relay, with no
  separation between remotes.
- Relayed transfers run on the host with its network access, separately from
  the sandbox's HTTP(S) filtering policy.
- Sandbox requests select only a fetch or push and a remote the host repository
  defines. They cannot choose host commands, arguments, repositories, hooks or
  configuration, and are never retried in the sandbox. Custom
  `HOST_COMMAND_POLICY` cannot alter the relay.
- A stopped relay-only container may resume only after retiring its previous
  forwarding service and draining its transfers. Retired workers cannot start
  new transfers, and interrupted transfers are never replayed. Automatic
  recovery does not apply to user-defined host commands or a running container
  with unhealthy forwarding.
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
- Push protection blocks only commits changing protected paths. Code the
  sandbox writes can still run wherever it runs, such as CI or your host after
  a merge. `direct` lets the sandbox publish under your identity, subject to
  the remote's own permissions and branch protection.
- With `GIT_RELAY=off` the sandbox can write the host `.git`, so host Git in the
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
