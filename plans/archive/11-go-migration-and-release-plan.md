# 11. Go migration and next release

## Intent

Start after the user reviews 10.9.6 and any approved work in 10.9.7 is complete. Simplify host access, complete the Go migration and assess the resulting product before the next release. Implement each member separately and keep all six CI gates passing throughout. Release 11.0 through 11.6 together with plans 13 through 17.1.2. [R1](#r1-release-boundary)

### Order and ownership

1. **11.0** removes general host command forwarding before the migration and preserves the dedicated Git relay. [R2](#r2-scope)
2. **11.1** moves the frontend to Go, exposes the standalone core, asks before disabling Git relay isolation and preserves personal editor settings.
3. **11.2** moves the host core to Go through 11.2.5. Plan 11.2.2.1 measures and optimizes Podman tests once the resource code is in Go. Plan 11.2.1 makes new homes persistent by default. The first task in 11.2.2 is to stop copying the host's Git identity.
4. **11.3** moves substantive container management into Go and separates editor test setup from shipped behavior.
5. **11.4** separates management settings from development settings and verifies which checks require a real user session.
6. **11.5** inherits image settings in development sessions, checks their interaction with Git preferences, ignores application startup defaults and ships the image guide. Investigate whether the session environment alone supports downloads without editing personal curl and wget settings.
7. **11.5.0.1** removes the GNU coreutils requirement from installed copies and fixes small defects found while reviewing the migration.
8. **11.5.0.2** replaces the text interface left between the core's packages with direct Go calls, without visible changes other than separate fixes for existing bugs.
9. **11.5.1** retires avoidable Bash tests and tooling in seven separately reviewed plans through 11.5.1.7. Share Python modules across tests, packaging and release automation where behavior overlaps.
10. **11.5.2** gives values still copied by hand one source or a check that catches drift.
11. **11.6** assesses the installed release candidate in a disposable Linux VM, following a task from a failing test in the sandbox through host review. Review findings and remaining risks before release.

Keep the Bash installer, shell integration and external tools where they serve their purpose. Replacing OpenSSH, eliminating package managers, expanding distribution support, VM execution and image compatibility work beyond 11.5 are outside this release. [R2](#r2-scope)

### Acceptance

Address 10.9.6's deferred findings in their assigned plans. Apply the test rules in `AGENTS.md`. Before combining or replacing cases, demonstrate that the retained tests catch each distinct jailbox failure. Retire dependency-only checks. Update `tests/core-verification.md` when coverage moves. Keep real enforcement, interruption, recovery and end-to-end checks. Use standard-library Python for new or substantially rewritten external tests and runners. [R2](#r2-scope)

Verify installation, the final public interface and security claims against the release candidate. Create a sandbox clone with the candidate and verify that recovery preserves the clone, uncommitted edits and unpublished commits. The maintainer reviews the assessment from 11.6 and decides whether to repeat any checks or proceed with release. [R1](#r1-release-boundary)

Recheck the final `README.md` against 10.9.5's four reader questions and its example of fixing a failing test while the host has unfinished edits.

Before plan 14 removes the comparison with v0.5.2, save its final output and check that the release notes cover every change it lists, including the split between `jailbox` and `jailcore`. Choose the version with `--bump minor`. Explain how home retention works and when to set `EPHEMERAL_HOME=true` to discard new homes on stop.

Review the release notes against the candidate. Explain when jailbox asks to mount the original Git checkout directly, and which editor settings developers can change. For 11.5, explain that SSH sessions automatically inherit image settings, including `GIT_*` and, when filtering is off, proxy settings. Warn about changes to program startup and relay launch checks. Link to the examples and exceptions in `docs/image-compatibility.md`.

Tell script authors about the breaking change. They must replace environment-driven `jailbox COMMAND` calls with `jailcore COMMAND` for validation, launch, attachment and cleanup. Explain that Git projects now default to an independent clone of committed work, so uncommitted host changes are absent unless `GIT_RELAY=off`. `connection-info` adds two trailing records to the original five, which parsers must accept. `reset`, `review-prepare` and `review-apply` are new. Tell callers to check their supported version range. `jailbox reset` and `jailbox --clean` now ask for confirmation. `jailcore` runs without prompting.

Explain that installed copies no longer need Bash 4.4 or GNU coreutils, while source builds still need `sort -z` (11.5.0.1).

Explain that jailbox stops copying the host's Git name and email. Removing the old mount can reveal a previously hidden `~/.gitconfig` or leave Git without a configured identity. Warn that an image's `GIT_AUTHOR_EMAIL` can override `user.email` for the commit author, including on commits published through the relay. Link to the instructions for checking and setting the identity before committing.

Before release, and before running `src/jailbox` from the checkout on the host, the maintainer reviews every change to `.github/workflows` and `src/jailbox` since `3a20a1f`, the host commit before the migration. The sandbox can publish them without host approval. List those changes in the release handoff, for example with `git log -p 3a20a1f..HEAD -- .github/workflows src/jailbox`.

This release still reads v0.5.2's file paths and compatibility history column. Plan 17.2 removes that code after publication.

Complete plans 13 through 17.1.2 before the release, then repeat the installed package checks from 11.6 on the final package. In that assessment, also interrupt a launch, a fetch and a review with computer sleep, a network change, a full disk and a host restart. Check that committed and uncommitted sandbox work survives, that repeating the command recovers, and that error messages lead to a fix.

Release notes also explain the minimum Podman version from plan 16 and the exact network allowlist from plan 17, including how to keep allowing subdomains.

Use the packaging tools from 11.5.1.4 and the release workflow from 11.5.1.6. Verify current dependency pins, run fresh lint, portable, runtime, full matrix, editor with both editors, and relay on the exact release commit, and validate the versioned package built with the same Go release before publication. This plan does not authorize publishing a release.

## Implementation detail

Use the member plans for implementation and verification. Keep the assessment separate from the six CI gates. Track evidence against the commit and artifact it covers.

### Design rationale

#### R1. Release boundary

With no current users waiting for an intermediate release, delaying publication avoids shipping a temporary interface and lets the assessment cover the architecture users will receive. Smaller independently tested changes limit the cost of diagnosing regressions.

#### R2. Scope

Moving tests with the code avoids rebuilding Bash fixtures for Go internals. External tests can keep verifying the same user workflows throughout the migration. Removing the general command runner first avoids porting its permission model, wrappers and tests. Finishing the test and packaging migration before assessment lets reviewers check the artifact produced by the release tooling that will ship it. Rewriting useful external tools or adding a VM backend would extend the work without being necessary to reach that goal.

## Implementation report

Plans 11.0 through 11.6 completed the Go migration, repository tooling changes and initial installed-package assessment. The member reports record implementation differences, review resolutions and checks. The private assessment still needs maintainer review.

The user approved separating release preparation from the completed migration. Plan 14 takes over saving the final v0.5.2 comparison and checking the notes before removing its reader. Plan 17.1.3 takes over the final assessment, documentation and release checks, including the original deadline for maintainer review before running the checkout launcher on the host. Publication remains unauthorized.

The user approved archiving this umbrella plan. The documentation review checked member reports and plan references. No product tests or release gates ran during archiving.
