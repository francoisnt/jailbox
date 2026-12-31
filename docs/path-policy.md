# Project path protection

The relay controls which changes can leave the sandbox through Git. Local
permissions help prevent accidental edits in the clone.

| Configuration | Purpose |
|---|---|
| `WRITABLE_PATHS` | Limit ordinary editing to selected files and folders. |
| `READONLY_PATHS` | Block publication and discourage accidental edits. |
| `REVIEW_REQUIRED_PATHS` | Allow edits in a clone but require host review before publication. |
| `PROTECTION_ANCHORS` | Apply automatic review protection without granting write access. |

The default is writable. If you specify any `WRITABLE_PATHS`, the default
becomes read-only. More specific rules can override the default as described
below.

## Requirements for every configured path

Each configured path must:

- Be a nonempty, literal path relative to the project root, such as `src`
  or `src/config.json`. Paths are not glob patterns.
- Refer to a regular file or directory if present.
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

Jailbox does not follow symbolic links inside a configured directory to
extend protection to their destinations; protection applies to the
configured pathname, not to destinations reached through links.

## Nested and overlapping paths

The grids show which policy wins when more than one declaration covers a
path.

For explicitly configured writable, read-only and review-required paths,
the most specific entry wins. This allows a developer to deliberately
choose a more permissive policy for a child of a restricted directory.
Read-only wins an exact tie with review or writable.

### Nested declarations

The row is the parent directory `a`, the column its child `a/b`, and the
result applies to `a/b/file`.

| Parent ↓ / Child → | Writable | Read-only | Review required |
|---|:---:|:---:|:---:|
| Writable | Writable | Read-only | Review required |
| Read-only | Writable | Read-only | Review required |
| Review required | Writable | Read-only | Review required |

### Overlapping declarations

When multiple declarations apply to the same path, the precedence is:

**Read-only > Review required > Writable**

| Declaration A ↓ / B → | Writable | Read-only | Review required |
|---|:---:|:---:|:---:|
| Writable | Writable | Read-only | Review required |
| Read-only | — | Read-only | Read-only |
| Review required | — | — | Review required |

Declaration order does not matter; reversed pairs (—) have the same
result as their displayed counterparts. An exact duplicate has the same
effect as a single declaration.

Replacing or removing an ancestor of a protected path also counts as a
change to that protection.

## Clone permissions and publication

The sandbox works in its own Git clone. The host checkout is not mounted.
Untracked host files are not copied into the clone, and jailbox reads its
trusted launch configuration from the host, not from the clone.

### Filesystem access

| Effective path policy | Local file permissions |
|---|:---:|
| Writable | Read-write |
| Read-only | Read-only |
| Review required | Read-write |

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
after checkouts, switches, merges, rewrites, and commits when the root is
read-only or there are read-only paths. With a writable root and no read-only
paths, only launch restores write permissions cleared by hand. Jailbox adds
these hooks and a pre-commit check to the clone's local Git configuration
alongside existing hooks. If your Git settings already use one of those
hook names, jailbox warns and skips that hook. The next launch reapplies the rules after other operations, such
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
transfer. Review-required changes need host approval. Read-only
changes are prohibited. For publication, valid Unicode
path components also match by canonical normalization and full case folding,
on every platform. The stricter of literal and normalized publication
results applies; aliases never extend writable lanes. Non-UTF-8 components
match by their actual bytes. If normalization is ambiguous (such as a long
run of combining marks requiring a separator), publication is refused.

| Effective path policy | Sandbox push (`direct`) | Sandbox push (`hold`) | Host fetch and explicit `jailbox-check` |
|---|:---:|:---:|:---:|
| Writable | Allowed | Refused | Allowed |
| Read-only | Refused | Refused | Refused |
| Review required | Needs host approval | Refused | Needs host approval |

The relay checks every commit new to the destination, including on a new
branch. For a merge it checks the full comparison against each parent
separately. It prefers a passing comparison, then a comparison that needs
only approval, then one with a prohibited change. For equal outcomes, the
first parent in Git's order wins. Findings name the selected parent.
This lets a merge carry protected versions already in trusted history.
Every earlier new commit still gets its own check. If any comparison
cannot be completed, the check fails.

`jailbox review [BRANCH]` shows the review-required changes for each commit
the user still needs to see, using the relay's selected comparison. An
approval applies to the shown comparison of that exact commit and to the
path policy used for review. It gives no approval or trust to that commit's
ancestors. Read-only changes remain prohibited. See the
[host review workflow](development.md#review-and-publish-from-the-host).

`git push jailbox-check HEAD` reports separately when a commit needs host
approval. The pre-commit hook allows an approval-only refusal so review work
can be committed. An explicit pass covers committed history only.
The relay's check endpoint publishes nothing. A manual push redirected
elsewhere can publish. Review and check operations trust the host checkout's
history and completed copies of host remotes. A `direct` push to a real remote
trusts only that destination's history. The other relay push rules and
upstream permissions still apply.

## Read the launch rules in the sandbox

Open `/run/jailbox/path-policy.txt` for the effective rules, exceptions,
protection anchors, publication outcomes, and configuration digest. It
also shows the recorded host commit. This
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

| Path (when applicable) | Sandbox clone | Special protection behaviour |
|---|---|---|
| `jailbox.conf` (file-driven launch, even with `--config`) | Review required | — |
| Selected in-project configuration file (`--config`) | Review required | — |
| Selected Containerfile or Dockerfile (when building the image) | Review required | — |
| `HOME_SETUP_SCRIPT` | Review required | — |
| `SETUP_INPUT_SCRIPT` | Review required | — |
| `.git` | Permissions left alone | The clone has its own Git metadata. Publication retains the default writable exception for this name, subject to explicit rules. |

A dash means there is no additional exception beyond the automatic-protection
rules above.

`PROTECTION_ANCHORS` is an optional array in `jailbox.conf` and the machine
interface (`JAILBOX_CONFIG_PROTECTION_ANCHORS_n`). File-driven launches include the
default and selected project-local configuration files in this list in
addition to any configured entries. Machine callers may supply their own
entries. The core's other
automatic protections apply independently.
Automatic review paths absent from the clone retain publication protection
without creating placeholder files.

Launch inputs continue to come from the host even when their copies in the
clone can be edited.
