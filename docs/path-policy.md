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
be symlinks, even when the final pathname is absent. Publication rules remain
effective by pathname, independent of the clone's file types.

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

Hidden wins relay publication checks. Local clone permissions use the
ordinary rules with hidden declarations omitted.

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

| Effective path policy | Local file permissions |
|---|:---:|
| Writable | Read-write |
| Read-only | Read-only |
| Review required | Read-write |
| Hidden | Ordinary policy |

Jailbox mounts the clone as one writable tree. At each launch, including
reuse, jailbox resets the owner-write bit of regular worktree files in the
clone's Git inventory to match the rules, preserving their other permission
bits. Directories and private `.git` metadata keep their permissions. Files
with unresolved Git conflicts stay writable so you can resolve them. Jailbox skips
symbolic links, special files, and untracked files ignored by Git.
Files inside nested repositories and submodules keep their permissions.
Ignored untracked files receive local protection once added and
reconciled. Publication checks still apply to their names.

The permissions are advisory. Owners can change them, and tools that
replace files can write a new file at a protected name. Git can switch
branches, pull, merge, rebase, and resolve conflicts in the same sandbox.
Install Git 2.54 or newer in the image to have jailbox reapply permissions
after checkouts, switches, merges, rewrites, and commits. Jailbox adds
these hooks and a pre-commit check to the clone's local Git configuration
alongside existing hooks. The next launch reapplies the rules after other operations, such
as reset, restore, or stash, and when older Git replaces protected files.

Configured paths can be absent from the host, the clone, or both.
Jailbox applies the rules to files as they appear and never needs
to create a directory to make a writable lane available.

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
review fetches. For publication and tracked-path checks, valid Unicode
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

The relay checks every commit new to the destination repository, even when
the target is a new branch. For a merge, it compares the full set of changes
against each parent separately. A push can pass if one comparison changes
only writable paths. A host review fetch prefers a comparison with only
writable changes, then one with changes that require review, over one that
must be excluded. For equal outcomes the first matching parent in Git's
parent order wins. Findings for a merge name that parent. The rule lets you
merge protected versions already in the destination's history. Changes
across different parents cannot be combined to pass, and all earlier new
commits still have to pass their own checks. If any comparison cannot be
completed, the check fails.

The sandbox can check its commits in either relay mode before handoff.
On the host, `jailbox review BRANCH` shows review-required changes in each
new commit against the same parent the relay selected. The summary covers
every file approval changes on the target branch. Approval of launch inputs,
including automatic protection anchors, affects the next launch. A
read-only or hidden violation excludes the candidate. See the
[host review workflow](development.md#review-and-publish-from-the-host).

`git push jailbox-check HEAD` uses the host review decision, including its
merge rule. A pass covers committed history only and publishes nothing.
Review and check operations trust the host checkout's existing history
and the relay's copies of host remotes as last fetched. In `direct`, a
push to a real remote still applies that destination's own rules and history.

Other relay push rules and upstream permissions still apply. The developer
can review the reported changes and publish from the host using ordinary Git.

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
publication policy.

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

## Read the launch rules in the sandbox

Open `/run/jailbox/path-policy.txt` for the effective rules, exceptions,
protection anchors, publication outcomes, and configuration digest. It
also shows the recorded host commit when the relay is active. This
read-only file is fixed at launch. It can differ from the configuration
in the clone and does not name the exact source file or its uncommitted
contents. Protected-path relay refusals point to this file.

Point project instructions such as `AGENTS.md` to this file and tell agents
to ask the host developer when a protected file needs changing. Jailbox
leaves your instruction files alone.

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
| `.git` | Permissions left alone | Ordinary policy | The clone has its own Git metadata. Publication retains the default writable exception for this name, subject to explicit rules. |

A dash means there is no additional exception beyond the automatic-protection
rules above.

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

