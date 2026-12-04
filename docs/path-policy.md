# Project path protection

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

Every declaration is validated against the trusted host checkout, including
entries overridden by another rule. Existing host path components must not
be symlinks, even when the final pathname is absent. In the relay clone,
only paths used as mount sources require these
filesystem checks. Publication rules remain effective by pathname,
independent of the clone's file types.

Distinct hidden entries cannot contain one another. Hidden paths must not
overlap selected setup scripts or the host command policy.

Jailbox does not follow symbolic links inside a configured directory to
extend protection to their destinations; protection applies to the
configured pathname, not to destinations reached through links.

Without the relay, hidden paths must exist on the host. With the relay,
they may be absent, including directories reserved by ignore patterns such
as `secrets/`. In either Git mode, each hidden path must be ignored
by Git and must contain no tracked entry in the index or current commit.
A path inside a tracked submodule is also refused. Jailbox checks on each
launch (including reuse) and on validation, using the host's effective
repository and user ignore rules. If the check fails, correct the ignore
rules or choose an untracked path and retry; jailbox does not change your
ignore rules, index, or history. Changes to ignore files are caught on the
next launch or validation; you may explicitly protect those files too.

## Nested and overlapping paths

The grids show which policy wins when more than one declaration covers a
path. The winning policy has different effects depending on the relay mode,
as described in the sections below.

For explicitly configured writable, read-only and review-required paths,
the most specific entry wins. This allows a developer to deliberately
choose a more permissive policy for a child of a restricted directory.
Read-only wins an exact tie with review or writable. Hidden always takes
precedence for publication and for masking without the relay.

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

Hidden wins relay publication checks. For clone mounts, disregard hidden
declarations and apply the other rules normally.

Replacing or removing an ancestor of a protected path also counts as a
change to that protection.

## With the Git relay (`GIT_RELAY=direct` or `GIT_RELAY=hold`)

The sandbox works in its own Git clone. The host checkout is not mounted.
Untracked host files are not copied into the clone, and jailbox reads its
trusted launch configuration from the host, not from the clone.

These requirements concern the host checkout. A valid configured path may
be absent from either the host checkout or sandbox clone; the declarations
reserve pathnames, including hidden names.

### Filesystem access

| Effective path policy | Normal mode | Maintenance mode |
|---|:---:|:---:|
| Writable | Read-write | Read-write |
| Read-only | Read-only | Read-write |
| Review required | Read-write | Read-write |
| Hidden | Ordinary policy | Ordinary policy |

Hidden names have no runtime masks in either relay mode, and do not grant
write access. The sandbox can create its own files there if ordinary mounts
permit it.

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
| Hidden | Ordinary policy | No hidden placeholder |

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

If a regular file occupies a parent pathname, its descendants are absent:
normal launch skips their individual mounts, including writable lanes that
cannot be created without replacing the existing file. Publication rules
still apply to those pathnames. Recorded sources of a restarting container
must still pass their required filesystem checks.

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
maintenance mode. For publication and tracked-path checks, valid Unicode
path components also match by canonical normalization and full case folding,
on every platform. The stricter of literal and normalized publication
results applies; aliases never extend writable lanes. Non-UTF-8 components
match by their actual bytes. If normalization is ambiguous (such as a long
run of combining marks requiring a separator), publication and hidden-path
tracking checks refuse rather than assume that names are different. Git
ignore matching uses native Git semantics; a Git diagnostic makes a
hidden-path check fail even when Git would otherwise succeed.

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

Untracked host files are not copied into the clone. There are no hidden
masks or hidden placeholders. Publication restrictions reserve these names
on the host. Content already in Git history, coming from remotes, retained
in a clone, or deliberately supplied by launch inputs or image builds is
outside this guarantee. The check does not continuously monitor future commits.
General host command forwarding is unavailable with the relay.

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
metadata. Filesystem mounts are not a substitute for the relay's Git trust
boundary.

### Host command forwarding

General host command forwarding (`HOST_COMMAND_POLICY`) is optional. Use it at your own risk: approved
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
| `HOST_COMMAND_POLICY` | Not available | Read-only | Requires inactive relay |
| `.git` | Writable | Ordinary policy | The relay grants the clone's private Git metadata a writable lane; explicit protection still applies, but `.git/config` must remain writable. The host's `.git` is not mounted. |

A dash means there is no additional exception beyond the automatic-protection
rules above.

The relay requires effective writable filesystem access to the clone's Git configuration.

`PROTECTION_ANCHORS` is an optional array in `jailbox.conf` and the machine
interface (`JAILBOX_CONFIG_PROTECTION_ANCHORS_n`). File-driven launches include the
default and selected project-local configuration files in this list in
addition to any configured entries. Machine callers may supply their own
entries. Without the relay, effective review protection is read-only. The core's other
automatic protections apply independently.
Automatic review paths absent from the clone retain publication protection
without creating placeholder files.

Launch inputs continue to come from the host even when their copies in the
clone can be edited.

Without the relay, explicitly protecting Git metadata can prevent accidental
changes but does not establish the integrity of a sandbox-accessible Git
repository.

