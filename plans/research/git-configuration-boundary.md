# Who owns Git settings in a development session?

Research note · 15 December 2026 · checkout `23b3462` · decision and follow-up added 16 December 2026

**Keep automatic image inheritance independent of this decision.** Choosing Git's global file can prevent an image's XDG settings from changing Git behavior while leaving other tools alone. It cannot guarantee where a push goes. Keep 11.4's separate management environment, checks of each managed push destination and host enforcement in every design that uses the relay.

**Decision for 11.2.2.** Leave commit identity to Git and the developer. Remove automatic host identity copying and the read-only mount. Developers can use ordinary Git commands or automate their choice through home setup, with an approved host input script if needed. Plan 11.5 verifies how inherited image settings affect that choice. The experiments below compare ways to supply defaults and explain Git's file selection.

## What changes for developers

At the reviewed checkout, [Git in the sandbox](../../docs/development.md#use-git-in-the-sandbox) describes how jailbox mounts a read-only `~/.gitconfig` if it can copy either the host name or email. This hides any existing file at that path until the mount goes away. With neither field, jailbox mounts nothing. A failed global write with a mounted identity is already a limitation. Losing global writes when no identity is available would be a regression.

The experiments used an image-specific `XDG_CONFIG_HOME` and omitted image-defined `GIT_*` variables. B through D set `GIT_CONFIG_GLOBAL` themselves. These are fixture conditions. Plan 11.5 reserves personal XDG paths and inherits image-defined `GIT_*` in developer sessions.

| Design | What Git reads from the home | Ordinary `git config --global` writes | Image settings still read |
|---|---|---|---|
| A. Original 11.5 proposal | Mounted identity when present, otherwise the existing `~/.gitconfig` | Fail with the mount. Succeed with a writable home file in the fixture. | System and image XDG files |
| B. Read-only global file with a writable include | Explicitly included `~/.config/git/config`, then managed identity | Fail even without host identity. Developers must target the include explicitly. | System file |
| C. B with `GIT_CONFIG_NOSYSTEM=1` | Same as B | Same as B | Neither system nor image XDG file |
| D. Writable global file with a read-only identity include | Existing `~/.gitconfig`, with an include for the separate identity file | Succeed. The position of an existing setting can change the effective result. | System file |
| E. One-time initialization | Ordinary writable `~/.gitconfig` in each new home | Succeed in the new home, even with an initially empty file | System and image XDG files |

The last column covers default lookup. Any loaded file can include other files. The fixture pointed XDG away from the home, so A also stopped seeing the retained `~/.config/git/config`. D omitted that file too. A migration to D would need to account for preferences in both home files, including homes created before the change.

## What the experiments showed

### Writing preferences and choosing an identity

Git writes to the selected global file. A writable include in B or C made a retained alias visible to Git, but adding an alias with `git config --global` failed. In D the write succeeded and the retained alias in `~/.gitconfig` survived.

In A, a complete host identity won over the image's `user.name` and `user.email`. With only a host name, Git used the image email. With neither, Git took both image fields. In B through D the image supplied neither field. Without another email source, `git var GIT_AUTHOR_IDENT` failed on this machine. Other systems may infer an address.

In D, the same successful `git config --global user.email new@example.invalid` produced two outcomes. With an existing email before the identity include, Git updated that earlier entry and the included host email still won. With the existing email after the include, or with only the include initially, the new email won. Both author and committer followed that order. In all three cases `git config --global user.email` printed the new value. A settings screen reading that value alone could therefore show a different address from the one used for commits.

### Hooks, system settings and remote destinations

Only A picked up the image XDG file's `core.hooksPath` and `remote.origin.pushurl`. The latter redirected `origin` while leaving `jailbox-check` alone. A system `pushInsteadOf` rule changed the check destination in A, B and D. C excluded that rule along with the fixture's `filter.lfs.required` and `safe.directory` entries. Disabling system configuration can discard useful image setup along with conflicts.

A writable include in B and C could supply a push URL. Repository-local push URLs were effective in all four designs, sometimes alongside another destination. Check the complete list for every managed remote. These observations concern Git's choice of destination. No transfer occurred.

### Follow-up on one-time initialization

With Git 2.47.3, three isolated repositories had an existing XDG Git file and either no `~/.gitconfig`, an empty one or one containing a dummy host identity. Global name and email edits went to the XDG file in the first case and the home file in the other two. Actual commits used the edited name and email in all three. This explains why E creates an empty file even without host values. The experiment used a writable XDG file and did not exercise real home creation or upgrades.

## What still needs verification

- **Retained homes.** Test an upgrade with and without a previously hidden `~/.gitconfig`. Verify existing preferences and deliberate deletions survive and a fresh home receives no automatic host identity.
- **Tools and modes.** Compare real global writes from Git, Git LFS, GitHub CLI and editor integrations on supported image Git versions. Check actual commits and hook behavior. Compare relay and direct mounts separately. With the relay off there are no managed remote destinations to protect, so the benefit of changing Git lookup there rests on identity and customization.
- **Launch and repair.** Verify noninteractive checks finish within a bound and detect misdirected pushes after setup. Observe a login-only rewrite separately in a real terminal without pushing. Demonstrate recovery without losing the retained home or unpublished work. Repeat with 11.5's inherited settings.

## Technical summary

The original comparison of A through D used Git 2.47.3 on Linux x86_64 as a non-root user. Twelve temporary repositories covered four designs and three host identities. Each had an isolated home, synthetic addresses, an image XDG directory and a substitute system file selected by `GIT_CONFIG_SYSTEM`. The fixtures used non-writable parent directories to prevent lock-file creation for managed files. File mode alone allowed replacement in a writable directory. This approximates a failed write, without reproducing a read-only bind mount.

The probes compared effective configuration, global writes, `git var` and `git remote get-url --push --all`. Three additional fixtures varied identity include order. Only the follow-up for E created commits. Neither experiment involved pushes, hook execution, Podman launches, SSH sessions or editor tests. The system entries were markers. The tests establish which settings Git read, without measuring how often images supply them or how individual clients react.

See [Git's file selection and write rules](https://git-scm.com/docs/git-config#_files), [includes](https://git-scm.com/docs/git-config#_includes) and the identity mount in `src/host/core/resources/runtime-files.sh` at checkout `23b3462`.
