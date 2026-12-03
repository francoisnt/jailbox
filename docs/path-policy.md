# Project path protection

> Working draft of the target behaviour after 10.4 and 10.5, not a
> description of the current release.

Jailbox controls which project files the sandbox can edit and, when the Git
relay is active, which changes it can publish. The two protections are
separate.

Choose the appropriate path list:

| Configuration | Purpose |
|---|---|
| `WRITABLE_PATHS` | Limit ordinary editing to selected files and folders. |
| `READONLY_PATHS` | Prevent accidental edits to files and folders. |
| `REVIEW_REQUIRED_PATHS` | Allow edits in a clone but require host review before publication. |
| `PROTECTION_ANCHORS` | Apply automatic review protection without granting write access. |
| `HIDDEN_PATHS` | Keep private host files out of the sandbox. |

The default is writable. If you specify any `WRITABLE_PATHS`, the default
becomes read-only. More specific rules can override the default as described
below.

## Requirements for every configured path

Each configured path must:

- Be a nonempty, literal path relative to the project root, such as `src`
  or `src/config.json`. Paths are not glob patterns.
- Refer to a regular file or directory if present. Whether the path must
  exist on the host depends on the relay mode.
- Stay within the project and contain no symbolic link components,
  including the final file or directory.
- Contain no `.` or `..` components, repeated slashes, trailing slash,
  colon or control characters.

For example:

| Path | Valid spelling? |
|---|---|
| `src` | Yes |
| `src/config.json` | Yes |
| `/src` | No: absolute path |
| `./src` | No: dot component |
| `src/../config.json` | No: parent component |
| `src/` | No: trailing slash |

Every declared path is validated, including entries that are overridden by
another rule. Existing path components must not be symlinks, even when the
final pathname is absent.

Distinct hidden entries cannot contain one another. Hidden paths must not
overlap selected setup scripts or the host command policy.

Jailbox does not follow symbolic links inside a configured directory to
extend protection to their destinations; protection applies to the
configured pathname, not to destinations reached through links.

### Additional requirements in Git projects

These requirements apply with or without the relay.

| Configuration | Additional Git requirements |
|---|---|
| `WRITABLE_PATHS` | None. |
| `READONLY_PATHS` | None. |
| `REVIEW_REQUIRED_PATHS` | None. |
| `PROTECTION_ANCHORS` | None. |
| `HIDDEN_PATHS` | Ignored by Git, no tracked or staged entries at or below the path, absent from the current commit, and not a tracked submodule or inside one. |

All effective Git ignore sources count, including `.gitignore`,
`.git/info/exclude` and the user's global ignore configuration. Jailbox
checks hidden paths on the host before launch and during validation. A
failed or unverifiable check refuses launch.

If the effective host ignore rules stop ignoring a hidden path, the next
launch or validation refuses it. Changes only in the clone do not change
the host's ignore rules. Ignore files themselves follow ordinary path
policy; list them in `REVIEW_REQUIRED_PATHS` if you want changes to require
host review. Validation does not prevent an accidental host commit made
before the next check.

Projects outside Git have no additional Git requirements.

## Nested and overlapping paths

The grids show which policy wins when more than one declaration covers a
path. The winning policy has different effects depending on the relay mode,
as described in the sections below.

For explicitly configured writable, read-only and review-required paths,
the most specific entry wins. This allows a developer to deliberately
choose a more permissive policy for a child of a restricted directory.
Read-only wins an exact tie with review or writable. Hidden always takes
precedence over publication and masking policy.

### Nested declarations

The row is the parent directory `a`, the column its child `a/b`, and the
result applies to `a/b/file`.

| Parent ↓ / Child → | Writable | Read-only | Review required | Hidden |
|---|:---:|:---:|:---:|:---:|
| Writable | Writable | Read-only | Review required | Hidden |
| Read-only | Writable | Read-only | Review required | Hidden |
| Review required | Writable | Read-only | Review required | Hidden |
| Hidden | Hidden | Hidden | Hidden | Invalid |

Two distinct nested hidden declarations are invalid.

### Overlapping declarations

When multiple declarations apply to the same path, the precedence is:

**Hidden > Read-only > Review required > Writable**

| Declaration A ↓ / B → | Writable | Read-only | Review required | Hidden |
|---|:---:|:---:|:---:|:---:|
| Writable | Writable | Read-only | Review required | Hidden |
| Read-only | — | Read-only | Read-only | Hidden |
| Review required | — | — | Review required | Hidden |
| Hidden | — | — | — | Hidden |

Declaration order does not matter; reversed pairs (—) have the same
result as their displayed counterparts. An exact duplicate has the same
effect as a single declaration.

With the relay, Hidden wins publication policy but does not determine
filesystem access: resolve the remaining non-hidden declarations and use
the resulting access policy. Without the relay, Hidden masks the path.

Replacing or removing an ancestor of a protected path also counts as a
change to that protection. Case and Unicode spelling comparisons in relay
publication can make the result stricter but never grant extra writable
paths.

## With the Git relay (`GIT_RELAY=direct` or `GIT_RELAY=hold`)

The sandbox works in its own Git clone. The host checkout is not mounted.
Untracked host files are not copied into the clone, and jailbox reads its
trusted launch configuration from the host, not from the clone.

These requirements concern the host checkout. A valid configured path may
be absent from either the host checkout or sandbox clone; the declarations
reserve pathnames. Hidden paths must still pass Git validation even when
absent from the host.

### Filesystem access

| Effective path policy | Normal mode | Maintenance mode |
|---|:---:|:---:|
| Writable | Read-write | Read-write |
| Read-only | Read-only | Read-write |
| Review required | Read-write | Read-write |
| Hidden | Inherit other permissions | Read-write |

Hidden paths do not create runtime masks with the relay. The sandbox can
create its own files at those names when its ordinary filesystem permissions
allow it.

When read-only mounts prevent a Git update, stop the normal sandbox and run
`jailbox maintain` on the host. This opens the clone and editor without
read-only or writable-lane mount restrictions. Maintenance changes only
project filesystem access and home setup:

- The clone is mounted writable as a whole.
- A separate temporary home uses the ordinary `HOME_SETUP_SCRIPT` and
  optional `SETUP_INPUT_SCRIPT` pipeline. Both scripts receive
  `JAILBOX_MODE=maintenance` (normal launches supply
  `JAILBOX_MODE=normal`), so they can select what to install or supply.
  Scripts that do not check the mode run their usual setup in maintenance
  too.

Publication, network and container security policies remain unchanged.
Stop maintenance to discard its temporary home and launch normally to
restore protection. The persistent home is not changed.

#### Paths that do not exist

The host and clone may be on different revisions. A configured path can exist
in either checkout, both or neither.

| Host | Clone | Normal mount preparation |
|---|---|---|
| Exists | Exists | Use actual clone path and type |
| Exists | Missing | Skip absent mount, except writable-directory rule below |
| Missing | Exists | Use actual clone path and type |
| Missing | Missing | Skip mount; warn for explicit declarations |

| Effective path policy | If present in the clone | If absent from the clone |
|---|---|---|
| Writable directory | Writable | Create the empty directory if needed for the lane and the host path is a directory |
| Writable file | Writable | No mount |
| Read-only | Read-only | No mount |
| Review required | Writable | No mount |
| Hidden | Inherit other access rules | No mount |

A missing writable directory is created only for an explicit
`WRITABLE_PATHS` lane, when needed and its host directory type is known.
If the path exists nowhere, jailbox does not guess its type. For example,
with `READONLY_PATHS=src` and
`WRITABLE_PATHS=src/generated`, jailbox creates an absent
`src/generated` before mounting `src` read-only and its child writable.
Otherwise the sandbox could not create the directory inside its read-only
parent. Git does not track empty directories, so this exception introduces
no placeholder files.

Publication protection applies to the configured pathname whether or not it
exists. If a path is absent, its parent determines whether the sandbox can
create it. A newly created read-only path in a writable parent is protected
against publication immediately, but becomes read-only only on the next
container creation.

Any individual mount source used in the clone must be a regular file or
directory with no unsafe symlink components.

### Publication

Publication controls which commits can leave the sandbox through the Git
relay. The sandbox can create local commits without publishing them. There
are two ways for those commits to leave the clone:

- The sandbox pushes to a host-configured remote using the relay.
- The developer runs `git fetch jailbox` on the host to retrieve sandbox
  branches for review. This does not publish them upstream.

The relay checks the changed paths in the commits before allowing either
transfer. Review-required changes must be published by the developer from
the host, while read-only and hidden changes are also excluded from host
review fetches. The same publication policy applies in normal and
maintenance mode.

| Effective path policy | Sandbox push (`direct`) | Sandbox push (`hold`) | Host review fetch |
|---|:---:|:---:|:---:|
| Writable | Allowed | Refused | Accepted |
| Read-only | Refused | Refused | Excluded |
| Review required | Refused | Refused | Accepted with review report |
| Hidden | Refused | Refused | Excluded |

These checks apply to commits newly introduced at the destination. Other
relay push rules and upstream permissions still apply. The developer can
review the reported changes and publish from the host using ordinary Git.

### Hidden host files

The additional hidden-path checks safeguard against accidentally tracking
private host files. Secrets
already in Git history, arriving from remotes or deliberately supplied through
image builds or launch inputs are outside this guarantee.

General-purpose host command forwarding is unavailable with the relay.
Configuring `HOST_COMMAND_POLICY` together with an active relay is invalid.
The Git relay uses its own restricted transfer service.

## Without the Git relay

With `GIT_RELAY=off`, or when the project is outside Git, the sandbox works
directly in the host project. There is no independent clone and no relay
publication policy. Maintenance mode is unavailable.

Since the sandbox mounts the real host project, every explicit path must
exist there before launch. There is no separate clone whose paths may be
missing.

### Filesystem access

| Effective path policy | Access |
|---|:---:|
| Writable | Read-write |
| Read-only | Read-only |
| Review required | Read-only |
| Hidden | Masked |

The entire project is writable by default, or read-only outside the declared
writable lanes if `WRITABLE_PATHS` is nonempty.

The same precedence grids apply without the relay. Review-required paths
are read-only and hidden paths are masked in this mode. For example, an
explicit writable child of a review-required directory is writable.

Hidden masks prevent access through the masked pathname, but do not remove
data from Git history, images or other copies.

In a Git project without the relay, the sandbox can modify the host's Git
metadata. Jailbox performs the same limited host Git inspection for hidden
paths as with the relay, using the host's effective ignore rules. It does
not run configured programs during this check.

The reason to use the same checks is consistency: host editors and developers
already use this shared Git checkout. The checks catch accidental tracking
but cannot establish the integrity of a repository the sandbox can modify.
Filesystem mounts are not a substitute for the relay's Git trust boundary.

### Host command forwarding

General host command forwarding (`HOST_COMMAND_POLICY`) is available only
without the relay and is optional. Use it at your own risk: approved
programs execute with your host permissions and can access files and
services beyond the sandbox's filesystem and network restrictions.
Jailbox refuses forwarding from hidden working directories, but this is
not a restriction on all files an approved program can access.

## Automatic path rules

Jailbox automatically applies rules to the following project-local paths.
Automatic review protection never grants write access. It changes an
otherwise writable path to review-required, while paths already read-only
(including those outside writable lanes) remain read-only. To make such a
path editable with review, declare it explicitly in `REVIEW_REQUIRED_PATHS`.
Hidden protection still takes precedence.

| Path (when applicable) | With relay (sandbox clone) | Without relay (host project) | Special protection behaviour |
|---|---|---|---|
| `jailbox.conf` (file-driven launch, even with `--config`) | Review required | Read-only | — |
| Selected in-project configuration file (`--config`) | Review required | Read-only | — |
| Selected Containerfile or Dockerfile (when building the image) | Review required | Read-only | — |
| `HOME_SETUP_SCRIPT` | Review required | Read-only | — |
| `SETUP_INPUT_SCRIPT` | Review required | Read-only | — |
| `HOST_COMMAND_POLICY` | Unavailable | Read-only | Cannot be configured with an active relay. |
| `.git` | Writable | Ordinary policy | The relay grants the clone's private Git metadata a writable lane; explicit protection still applies, but `.git/config` must remain writable. The host's `.git` is not mounted. |

A dash means there is no additional exception beyond the automatic-protection
rules above.

The relay's writable Git configuration requirement concerns effective
filesystem access; hidden-path Git validation applies independently.

`PROTECTION_ANCHORS` is an optional array in `jailbox.conf` and the machine
interface (`JAILBOX_CONFIG_PROTECTION_ANCHORS_n`). File-driven launches include the
default and selected project-local configuration files in this list in
addition to any configured entries. Machine callers may supply their own
entries. Without the relay, anchors are protected read-only. The core's other
automatic protections apply independently.
Automatic review paths absent from the clone retain publication protection
without creating placeholder files.

Launch inputs continue to come from the host even when their copies in the
clone can be edited.

Without the relay, explicitly protecting Git metadata can prevent accidental
changes but does not establish the integrity of a sandbox-accessible Git
repository.

