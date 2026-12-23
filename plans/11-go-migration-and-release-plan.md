# 11. Go migration and next release

## Intent

After 10.9.5, simplify host access, complete the Go migration and assess the resulting product before the next release. Implement each member separately and keep all six CI gates passing throughout. The series is one release unit. [R1](#r1-release-boundary)

### Order and ownership

1. **11.0** removes general host command forwarding before the migration and preserves the dedicated Git relay. [R2](#r2-scope)
2. **11.1** moves the frontend to Go, exposes the standalone core, asks before disabling Git relay isolation and preserves personal editor settings.
3. **11.2** moves the host core to Go in five steps through 11.2.5. Plan 11.2.1 makes new homes persistent by default. The first task in 11.2.2 is to stop copying the host's Git identity.
4. **11.3** moves substantive container management into Go and separates editor test setup from shipped behavior.
5. **11.4** separates management settings from development settings and verifies which checks require a real user session.
6. **11.5** inherits image settings in development sessions, checks their interaction with Git preferences, ignores application startup defaults and ships the image guide. Investigate whether the session environment alone supports downloads without editing personal curl and wget settings.
7. **11.6** assesses the installed release candidate in a disposable Linux VM, following a task from a failing test in the sandbox through host review. Review findings and remaining risks before release.

Keep the Bash installer, shell integration and external tools where they serve their purpose. Replacing OpenSSH, eliminating package managers, expanding distribution support, the VM frontend in 12 and image compatibility work beyond 11.5 are outside this release. [R2](#r2-scope)

### Acceptance

Move each component's unit tests into its Go packages in the same step as the code. Preserve failure and interruption coverage before removing the old tests. Use standard-library Python for new or substantially rewritten external tests and runners. Keep exercising real shells where required. Retire remaining Bash tests and tooling incrementally beyond this release. [R2](#r2-scope)

Verify installation, upgrade and recovery from the latest release, the final public interface and security claims against the candidate. Before approving release, the maintainer compares the intended release commit, exact Go version and packaging inputs with those recorded in 11.6 and repeats any checks affected by differences. [R1](#r1-release-boundary)

Verify the API comparison against the latest release, including the split between `jailbox` and `jailcore`. Explain what happens to existing homes and when to set `EPHEMERAL_HOME=true` to discard new homes on stop. Exercise the upgrade with a retained clone and unpublished work.

Review the release notes against the candidate. Explain when jailbox asks to mount the original Git checkout directly, and which editor settings developers can change. For 11.5, explain that SSH sessions automatically inherit image settings, including `GIT_*` and, when filtering is off, proxy settings. There is no opt-out. Warn about changes to program startup and relay launch checks. Link to the examples and exceptions in `docs/image-compatibility.md`.

Explain that jailbox stops copying the host's Git name and email. Removing the old mount can reveal a previously hidden `~/.gitconfig` or leave Git without a configured identity. Warn that an image's `GIT_AUTHOR_EMAIL` can override `user.email` for the commit author, including on commits published through the relay. Link to the instructions for checking and setting the identity before committing.

Use the existing release process. Verify current dependency pins, run fresh lint, portable, runtime, full matrix, editor with both editors, and relay on the exact release commit, and validate the versioned package built with the same Go release before publication. This plan does not authorize publishing a release.

## Implementation detail

Use the member plans for implementation and verification. Keep the assessment separate from the six CI gates. Track evidence against the commit and artifact it covers.

### Design rationale

#### R1. Release boundary

With no current users waiting for an intermediate release, delaying publication avoids shipping a temporary interface and lets the assessment cover the architecture users will receive. Smaller independently tested changes limit the cost of diagnosing regressions.

#### R2. Scope

Moving tests with the code avoids rebuilding Bash fixtures for Go internals. External tests can keep verifying the same user workflows throughout the migration. Removing the general command runner first avoids porting its permission model, wrappers and tests. The migration ends when jailbox owns its operational logic in Go. Rewriting useful external tools or adding a VM backend would extend the work without being necessary to reach that goal.
