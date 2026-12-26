# Repository instructions for coding agents

## Scope and purpose

These instructions apply to the entire repository. Read this file in full at
the start of each session; instructions supplied by an agent harness may be truncated.

jailbox is a Go frontend and Go machine CLI that wrap an existing development image
with OpenSSH and run it as a hardened Podman container. Security behavior and
the claims in the README are part of the product contract. Prefer small,
auditable changes and preserve secure defaults.

Always aim for the simplest solution that fully meets the requirements.
Add complexity only when a concrete improvement in maintainability, quality,
or readability outweighs its cost. Prefer fewer moving parts and existing
mechanisms when they serve the task well; explain the benefit when choosing
a more complex approach. Simplicity means easier to understand and maintain,
not merely fewer lines of code.

Keep shared rules and behavior in one place. Check existing modules
before writing new code. In Python, share focused modules across callers
and keep entry points thin. Extract common behavior when it serves the
same purpose, while keeping test expectations independent of the code
they verify.

A first-party orchestrator consuming jailbox's machine interface is planned,
not hypothetical. The machine-interface features in the 03.2 plan series
(`config-schema`, `status`, `connection-info` with forward-compatible trailing
fields, the version/bump policy and range pinning) exist for it; do not flag
them as speculative productization or complexity without a consumer.

## Product philosophy

> **Jailbox provides a predictable, restricted development machine. The project provides its tools. The developer owns their preferences. Git remains Git. The host controls publication.**

- **Take only the responsibility jailbox needs.** Before adding behavior,
  ask who should own it. Expand jailbox's role only when a concrete user
  need justifies the added complexity.
- **Respect each tool's conventions.** Let Git resolve its configuration,
  Podman build and run containers, and SSH manage connections. Keep jailbox
  responsible for the sandbox lifecycle, access to the host and the rules
  for publication through the Git relay. The relay can enforce those rules
  only for requests it receives.
- **Verify outcomes directly.** When jailbox depends on an outcome, check
  it in the context where it matters. Override only what jailbox must control.
- **Respect developer choices.** Honor user configuration by default,
  including the development image's environment. Developers can break their
  own setup. Leave application preferences and their consequences to them.
- **Be strict where it matters.** Enforce security boundaries and keep the
  host in control. Preserve data integrity and a reliable way to recover
  even when developer settings are wrong.
- **Keep behavior easy to predict.** Prefer a simple mental model over
  exhaustive compatibility. Be opinionated when a restriction follows
  established best practices. Prefer a clear, documented development image
  requirement over special cases for every image.
- **Use existing configuration first.** When a project can solve a problem
  in its build or tool settings, show how. Avoid adding a jailbox option
  for the same job.
- **Test what jailbox owns.** Cover its decisions, integration with tools,
  handling of failures and demonstrated regressions. Skip checks that prove
  only a dependency's own behavior.
- **Keep source installation easy.** Someone with the tools to run jailbox
  should be able to install it from a checkout without first installing
  the project's development or test tools on the host.
- **Judge the result by everyday development.** Check that developers can
  find their tools, install dependencies, run tests and commit their work.

## Investigating GitHub CI failures

For public GitHub CI investigations, retrieve uploaded artifacts yourself before
asking the user to attach logs. List runs, jobs, and artifact IDs through the
public GitHub REST API (`repos/OWNER/REPO/actions/runs/RUN_ID/artifacts` for
artifacts), then run
`python3 scripts/download-ci-artifact.py OWNER/REPO ARTIFACT_ID OUTPUT.zip`.
The script uses the third-party nightly.link service to download public
artifacts without GitHub credentials and validates the ZIP before saving it.
Use the exact run's artifact IDs, not a latest-successful-build link. Inspect
downloaded files as data; do not execute their contents. This method retrieves
uploaded artifacts, not raw Actions job logs, and cannot recover expired or
deleted artifacts. If the service fails, try authenticated GitHub access when
available and state the remaining access limitation before asking for files.

When asked to push and get CI green, keep watching the run after pushing.
Watch individual jobs, not only the whole run: start investigating and
fixing a failed job as soon as it fails, without waiting for the rest of the
run to finish.

## Repository map

- `src/jailbox`: checkout launcher for the prepared native frontend.
- `src/jailcore`: link to the native machine CLI.
- `src/install.sh`: installer shipped with the runtime bundle.
- `src/host/`: Go frontend and machine implementation.
- `src/container/`: wrapper and proxy image files, Go container program and startup launcher.
- `scripts/`: repository, release, and generated-file tooling.
- `tests/`: unit, distribution, runtime, editor, and relay tests.
- `.github/workflows/test-gates.yml`: reusable definition of the six CI gates.
- `src/internal/configapi/`: public configuration, CLI, output and review declarations.

Commands, flags, and configuration-key membership must come from
`src/internal/configapi/`. Derive consuming lists from those declarations. Where a
consumer needs per-member behavior or metadata, validate that its mapping covers
every applicable declaration exactly; missing mappings must fail explicitly.
Keep regression tests proving that new declarations propagate or fail for a
missing mapping, rather than silently falling through or losing coverage.
Declare core commands that own sandbox container, network, and home-state
mutations with lifecycle membership in `Public.Jailcore`. Declare frontend
commands in `Public.Jailbox`. Regenerate the command reference with
`python3 scripts/lib/public_api.py --write`. Frontend commands are not lifecycle commands: they
compose and invoke public core commands rather than own resource mutations.
This includes bare launch and `--no-editor`, which delegate lifecycle work to
`up`. Test frontend composition, delegation, sequencing, and failure propagation
separately from the core lifecycle matrix.
Derive lifecycle test membership directly from that public category.
Lifecycle commands also require validated test contracts and fault scenarios
in `tests/lib/lifecycle/contracts.py` before the matrix schedules them.

Keep host orchestration in `src/host/`, container behavior in `src/container/`,
maintenance scripts in `scripts/`, and test code in `tests/`.
Frontend implementation lives in `src/host/frontend/`, machine implementation in
`src/host/core/`. Core handlers, launch attempts and rollback live in
`internal/commands/`. Keep explicit operations in `internal/resources/` and
`internal/inventory/`, engine access in `internal/podman/`, machine configuration,
resource naming, path validation and digests in `internal/configuration/`,
and cross-resource validation in `internal/compatibility/` and
`internal/readiness/`. Resource packages do not call command handlers.
Shared detectors preserve command-specific inspection scope: status is inventory,
not attachment readiness, and recovery does not require valid launch policy.
Both host programs import the declarations directly. Keep `src/internal/configapi/`
self-contained with standard library imports so release tooling can print past
revisions. Go maintenance commands live under `src/internal/cmd/` or inside the
self-contained package they print. Shell tests and documentation tools read
the versioned JSON through `scripts/lib/public_api.py`.
The native frontend checks the exact bundled core version before delegation. Frontend code invokes core only through public CLI child
processes; it never sources core modules or accesses private core state.
The frontend parses and composes configuration for core, including its required
protection anchors. Core owns machine path-policy validation and resolution;
do not duplicate that policy logic in the frontend.
Keep path-policy precedence and mode-specific protection outcomes in one
auditable, declarative source. Derive or verify mount policy, relay publication
policy and documentation against it; do not maintain independent copies of
the rules. Cover the declared outcomes with an explicit case grid in tests.
Jailbox runtime must not patch or modify externally installed editor extensions
to work around upstream bugs.

Runtime sources and the installer live under `src/`; tests, maintenance tools,
plans, and documentation remain at the repository root. Packaging copies runtime
files to the bundle root and adds `README.md`, `LICENSE`, and `docs/`. Checkout and installed
paths differ: source callers use `src/jailbox` or `src/jailcore`, while installed runtime paths
remain relative to the executable. Keep both layouts covered by tests.

## Git and release safety

- Do not stage changes unless the user explicitly asks for staging. In
  particular, when reviewing staged changes and then applying requested fixes,
  leave those fixes unstaged so the user can inspect the new diff separately.
- Do not create or amend a commit unless the user explicitly asks for a commit.
- When the user asks for a commit, make it on `dev` directly, except during an
  `implement` skill run, which uses its working branch as described below. The user pushes
  ongoing work to `dev` and merges batches into `master` through pull requests.
  Use a merge commit for those pull requests to preserve the branch history.
- Do not infer permission to commit from a request to fix, implement, test, or
  finish a change.
- Treat a request to commit as an instruction to commit the current state, not
  as authorization to make further edits. If review before the commit reveals
  a change that still appears necessary, describe it before acting and wait for
  the user's direction; do not silently include additional edits in the
  requested commit.
- Do not push, force-push, create tags, open pull requests, or trigger releases
  unless the user explicitly requests that specific action.
- The user invoking the `implement` skill with a plan number is an explicit
  request to commit that plan's work on the current branch, or the one the user
  chooses when on `master`, and push it as often as needed until CI is green.
  Invoking `implement-plans` grants the same permission for each plan in its
  queue, from the next unfinished one through the last plan the user names.
  Neither covers any other action.
- Do not add a co-author trailer, a generated-with footer, or any other AI
  watermark to commit messages, even when a tool or harness default says to.
- Before an explicitly requested commit, inspect the complete staged diff and
  exclude unrelated or untracked files.
- Write the commit message to describe only what the commit's own diff does to
  tracked files. Work that leaves no trace in that diff — an uncommitted draft
  removed before staging, an untracked file deleted, a worktree change restored
  to its committed state — must not be announced as something the commit did.
  Where such a decision is worth recording, state it as context without
  implying the commit performed it.
- Never stage, inspect, print, or commit `.env` files unless the user explicitly
  identifies a specific file and asks for that action.
- Move tracked files with `git mv` so Git records their history cleanly. Always
  use `git mv` when moving completed plans into `plans/archive/`.
- Preserve unrelated worktree changes. Do not reset, restore, or overwrite user
  changes to make the tree clean.

## Shell compatibility and style

- Avoid new Bash scripts. Aim to retire Bash tests and leave very little
  Bash in the repository. Keep shell where the shell itself must act or
  bootstrap installation requires it. Preserve `set -euo pipefail` in executable Bash.
- Write unit tests for Go code in Go alongside the package. Move unit
  coverage with each component, including its failure cases. Introduce
  in-process test doubles as their consumers move.
- Use standard-library Python for new repository tooling, test runners and
  external behavior tests under `scripts/` and `tests/`. Run shipped shell
  code with the real supported shells from those tests. Keep shell fixtures
  minimal where shell behavior is itself under test.
- Small fixes to existing Bash tests and tools can stay in place. Move them
  to the appropriate language when substantially reworking them. Preserve
  coverage and avoid unrelated rewrites.
- When migrating Bash to Python, preserve behavior and outcomes. Never translate
  line by line. Design idiomatic Python with structured values, explicit results,
  exceptions for failures and context managers for cleanup. Prefer the standard
  library for data processing. Keep shell conventions at process boundaries.
- When replacing Bash, identify the behavior callers rely on, including
  failure handling and cleanup. Use the simplest design in the target
  language that preserves those outcomes. Drop obsolete shell workarounds.
- Keep host Bash scripts and fixtures compatible with Bash 3.2, including
  the installer, checkout launcher and build scripts. Installed Go programs
  must run without Bash. Use the Bash 3.2-safe `${array[@]+"${array[@]}"}`
  form for possibly empty arrays with nounset. For an array whose valid
  elements cannot be empty, test it with `${array[*]-}`.
- Keep `src/container/runtime/bin/jailbox-start` a thin POSIX `sh` launcher.
  The Go container program owns image setup, SSH startup, downloader settings
  and live checks. Run session checks over SSH and proxy checks inside the
  sidecar. Keep editor test settings in the editor fixtures.
- Quote expansions, use explicit error handling, and avoid evaluating project
  configuration as shell code.
- Validate configuration-derived and other untrusted associative-array
  subscripts before lookup. Never use an untrusted subscript in an arithmetic
  context where Bash may expand it more than once.
- Keep functions focused and follow the existing formatting and naming style.
- Keep substantive embedded programs in ordinary source files: container
  programs in `src/container/`, test machinery in `tests/lib/`, simulated behavior
  in `tests/fixtures/`, and Python helpers in `.py` files. Group related test
  helpers by subsystem and related fixtures by scenario; keep single-file
  fixtures flat. Installed container dependencies belong in `src/container/runtime/`, mirroring
  their paths beneath `/usr/local` (`bin/` programs and `lib/` data). Setup
  installs that tree with directory-based permissions. Pass inputs as arguments,
  environment variables, or stdin instead of interpolating data into code.
  Put substantial trap bodies in functions in the owning module. Tiny commands
  and expressions may remain inline; do not create a file for every one-liner.
  Include extracted programs in the applicable lint, syntax, packaging, and
  runtime checks, preserving stdin, exit status, cleanup, and cache behavior.
- Declare mutable host state in the module that owns its lifecycle. Keep shared
  project ID calculation in `src/internal/hostinputs/`, and editor state in
  `src/host/frontend/cmd/jailbox/editor.go`.
- Check critical prerequisites and mutations explicitly; `set -e` alone is not
  a failure contract. Before calling a function through `if`, `!`, `&&`, or
  `||`, check its callees too: that context can suppress errexit throughout the
  call chain, including subshell functions. Stop dependent work on failure and
  preserve nonzero status through cleanup.
- Check required data producers before trusting their output. A successful
  consumer of a command/process substitution does not establish producer
  success. Bash normally clears errexit in command substitutions;
  `inherit_errexit` preserves it but does not fix discarded producer statuses
  or conditional-call suppression. Empty output must not turn failure into
  absence or permission to mutate. Separate local declarations from fallible
  assignments when checking the assignment's status. Keep intentional advisory
  fallbacks distinct from required checks.
- Distinguish three kinds of state: temporary values stay local to a function;
  configuration and project identity are treated as read-only by convention
  once finalized; operation state, including attempted creations and rollback
  inventory, has one clear owner with explicit updates. Shared reads are fine;
  avoid hidden writes.
- Prefer pure decision helpers with explicit inputs where they simplify code.
  Keep external effects apparent and separate from decisions. Check required
  initialization at meaningful boundaries and retain useful module-owned state.
- Use subshells for bounded cleanup, directory, or shell-setting scopes that
  need no caller-state updates. Preserve caller traps and settings, explicitly
  handle failures, and clean up external effects; subshells only isolate shell
  state. Keep the design proportional to the demonstrated problem.
- Give temporary artifacts an operation-scoped cleanup owner. Failed preparation
  must not publish partial output; cleanup must preserve pre-existing resources
  and dependencies needed by survivors, and report failures without masking the
  original failure. Do not broaden lifecycle or concurrency guarantees through
  a shell-structure refactor.
- Apply these conventions to demonstrated problems and code being changed,
  rather than mechanically rewriting working functions. Add focused regressions
  for failure sequencing, publication, cleanup, or caller-state isolation where
  behavior warrants them; test conditional invocation when relevant, not merely
  the arrangement of helpers.

## Go code

- Keep one Go module rooted at `src/`. Put a role's entry point under its
  existing layer's `cmd/` and its private packages under that layer's
  `internal/`. Common packages under `src/internal/` import no role code.
  Core and container import only their own and shared packages. The frontend
  reaches core through the public CLI.
- The first two numbers of the `go` directive in `src/go.mod` name the Go
  series (`go 1.27` or `go 1.27.0` both mean 1.27), read by
  `scripts/go-series.sh`. Leave the directive and any `toolchain` line in
  whatever form Go's tools write. CI, releases, and the root `Containerfile`
  use the latest patch release of that series. Each controlled CI build uses
  one exact Go release from `scripts/go-version.py`; a release uses that same
  version for its gates and package.
  Build through `scripts/build-programs.sh` with cgo disabled. Checkout builds
  on the host use Podman with the Go image referenced by the root
  `Containerfile`; inside jailbox they use the development image's Go.
  CI and release tooling select the local toolchain explicitly. The runtime
  checkout-install smoke test exercises the separate Podman build path without
  replacing the controlled gate binaries.
  Checkout builds stamp `dev` and write to the ignored `src/libexec/`.
- Use `gofmt` and `go vet`. Put Go unit tests alongside their packages.
  Exclude Go sources and tests from runtime bundles. Keep Python in repository
  tooling and tests.
- Prefer the standard library. An external library must remove more complexity
  than it adds. Before adding an external library or expanding its approved
  use, explain what jailbox can stop maintaining, identify any new transitive
  dependencies, and obtain the user's explicit approval. Update the allowlist
  when approved.
- Use only the external Go modules on this allowlist, each for its stated purpose.
  - `golang.org/x/sys` for required OS calls missing from the standard library.
  - `golang.org/x/text` for Unicode normalization and case folding in Git path
    protection checks.
  - `github.com/tailscale/hujson` for updating editor profile settings in the
    frontend while preserving developer preferences and comments.

## Security invariants

Changes must preserve these properties unless the user explicitly requests a
documented security-model change:

- Read-only container root filesystem.
- No added Linux capabilities and `no-new-privileges` enabled.
- No Docker or Podman socket mounted into the development container.
- Project-scoped runtime state outside the project tree.
- Fresh SSH credentials and strict host-key checking.
- With the Git relay active, host Git never runs in a directory the sandbox
  can write. Sandbox requests may inspect only host history needed by
  `jailbox-check` and, with `GIT_RELAY_PROJECT_CONFIG=true`, the selected
  remote's connection and authentication settings against launch permissions.
  These inspections must leave the checkout unchanged, run no configured
  programs or hooks, and never contact remotes or fetch missing objects.
  Fail the request if inspection fails. Authorized transfers are separate.
  Without the relay, the sandbox can modify the host repository's
  Git metadata. In that checkout, permit only read-only host Git inspections
  for hidden-path validation. They must not run configured programs, fetch
  missing objects or contact remotes. An inspection failure must block launch.
- Protected project paths are validated before launch. With the relay, file
  permissions in the writable clone are advisory and only the relay enforces
  publication. Enforced read-only mounts remain in use without the relay.
  Hidden declarations
  reserve publication names with the relay, and mask existing paths only
  without it. Git launch and validation require hidden paths to be ignored
  and untracked in the host index and current committed tree. Relay path
  publication applies the stricter literal and canonical caseless Unicode
  outcome; normalized matching must never expand writable lanes. The relay socket
  accepts only Git transfers and readiness probes. Review-required
  changes can be published by the sandbox through the relay only when the host
  has approved them through host review. Automatic review protection cannot
  be removed by writable declarations and never
  grants write access. Trusted launch inputs come from the host checkout.
- Egress mode has no direct external route; outbound HTTP(S) passes through the
  allowlisting proxy sidecar.
- Configuration remains a strict data format and cannot execute shell syntax.

When changing a security-sensitive path, update or add a regression assertion
at the lowest useful layer and ensure the README threat model stays accurate.

## Test gates

Ordinary Go unit tests, `tests/run dev` and the portable gate must run
without Podman. Use test doubles there. Run real Podman checks only in
the appropriate integration gates, including creation and inspection in
runtime and interruption and recovery in matrix.

Choose the least costly test that reliably catches the failure. When it
needs Podman, compare the cost of suitable operations including setup and
cleanup. Reuse existing end-to-end workflows
to catch dependency regressions. Verify security and recovery promises in
the real environment. Before combining tests, show where each distinct
failure will still be caught.

Measure local feedback time with repeated, representative edit and retest
cycles. For CI timings, use normal runs before and after the change.
Record run IDs and revisions. Compare matching jobs and shards, using phase
and suite timings in uploaded logs where available. Match workloads, runner
types, tool versions, worker counts, resource limits and cache conditions.
Report total worker time, time along the slowest CI path and queue delays
separately. For both local and CI measurements, claim savings only when
they exceed the variation across comparable runs. Record gaps in the evidence.

There are six primary test gates:

```bash
tests/run lint
tests/run portable
tests/run runtime
tests/run matrix
tests/run editor
tests/run relay
```

`matrix` owns the full lifecycle state and interruption matrix. It prepares
its required images independently; `runtime` owns checkout installation with
real Podman, container security and the headless CLI system test.

`tests/run` with no argument runs those same six gates in order and stops at
the first failing suite. It validates every selected gate's prerequisites
before the first suite, so an environment missing Podman, an editor, or a
display fails immediately instead of after the earlier gates.

Keep platform coverage claims explicit and evidence-based. Releases run
portable and installation tests on macOS. Runtime, matrix, editor, and relay CI run on Linux.
Explain the hosted Mac virtualization limitation in user documentation, and do not
present portable tests, Linux results, or Intel results as Apple Silicon runtime
verification. Record actual checks and platform/tool versions before claiming
manual Mac coverage; distinguish a smoke check from a full gate.

- `lint`: full ShellCheck, Ruff, Go formatting, and `go vet`. CI runs it once
  on Linux. Requires ShellCheck, Ruff, and Go from the series in `src/go.mod`.
  Ruff checks every Python file with the bug-finding rules in `ruff.toml`
  and requires Ruff formatting; run `ruff format` before committing Python.
  Its version is pinned in the root `Containerfile` and the CI lint job; keep
  them equal.
- `portable`: generated-file checks, every suite in `tests/unit/`,
  `tests/harness/parallel/`, and `tests/harness/exclusive/`,
  syntax checks, Go tests, cross-platform builds, release packaging, and the
  install/update/uninstall lifecycle.
- `runtime`: checkout installation without host Go, wrapper-image/container
  security assertions and the headless CLI system test. Requires Linux and
  Podman.
- `matrix`: required Debian image preparation and the full lifecycle state and
  interruption matrix. Requires Linux and Podman.
- `editor`: preparation of the positive wrapper images required by the selected
  editor, followed by real VS Code or VSCodium Remote SSH behavior. The runtime
  gate exclusively owns the editor-independent wrapper/container security
  contract and its negative image cases. Requires Podman, an editor, and a
  display or Xvfb.
- `relay`: end-to-end Git relay interaction between the host, sandbox and
  disposable SSH and HTTPS Git servers. Prepares its own images. Requires
  Linux, Podman, Git 2.34 or newer, SSH client and agent tools, OpenSSL, and
  the common Python and Go prerequisites. No host SSH or web server or editor
  is needed.

Keep editor-gate assertions focused on editor integration: actual editor
attachment, isolated settings, bootstrap, and reopen/switch behavior. Core SSH,
networking, proxy enforcement, and sandbox-security assertions belong in runtime
or matrix. Editor tests rely on public core readiness checks rather than
duplicate those assertions; a dependency failure can still fail an editor test.
Portable coverage includes frontend, core, and shared-product contracts within
one gate. Preserve core coverage when moving or removing duplicate assertions.
The matrix keeps relay lifecycle and interruption checks, editor keeps relay
behavior inside VS Code and VSCodium, and portable keeps the Go relay transport
and policy tests.

Product and release behavior tests belong in `tests/unit/` and run in a
bounded parallel pool. Keep their mutable fixtures isolated; do not depend on
shared paths, ports, or execution order. Tests of test runners, fixtures,
observers, and scheduling belong in `tests/harness/parallel/` and share that
pool. Suites that cannot safely share the pool belong in
`tests/harness/exclusive/` and run individually after the pool drains. Each
exclusive suite must explain its concrete constraint in a comment; bounded
child workers alone do not require exclusivity. Discover all three directories
automatically without a per-suite scheduling list. Write suites in Python.
Discovery rejects `.sh` suites. Keep suite basenames unique
across them.
All three directories remain part of portable, not separate user-facing gates.

For Markdown-only changes, skip `tests/run dev` and check the affected content,
such as links and cross-references. When a generated section changes, run
the corresponding generator's `--check`.
For other changes, run `tests/run dev` and the suites affected by the change.
For plans written before the dev suite existed, use dev and affected suites
instead of their blanket local portable requirement, unless the user explicitly
requests the full portable gate.
The dev gate includes Go formatting, vet for Linux and macOS, all native Go unit
tests, builds for all supported core and container targets, Windows frontend and shared-package
compilation, ShellCheck of staged, unstaged, and untracked shell files using their current
worktree contents, and Ruff checks and formatting of every Python file. Full ShellCheck and portable coverage
belong to CI; do not run full portable routinely after each local change.
`tests/run dev attachment exec` adds named product or harness suites to the fast defaults;
this is partial coverage, not an acceptance gate. Full portable still
includes every discovered product and harness suite. Repeat affected checks
when subsequent changes or failures invalidate their results.
The six gates run in CI, not locally. Do not run `tests/run lint`, `portable`,
`runtime`, `matrix`, `editor`, or `relay` (or bare `tests/run`) unless the user
explicitly asks. In the handoff, name the gates whose CI results the change
depends on, for example `runtime` for host, container, SSH, mount, network, or
lifecycle changes, `matrix` for lifecycle or matrix changes, `editor` for
editor integration changes, and `relay` for relay, transport and credential
changes.

Permission-sensitive test fixtures must explicitly set the permissions required
by their scenario rather than inherit the caller's umask. Verify relevant
changes under both `0022` and `0002`.
Tests that consume a Git identity must create an isolated dummy identity rather
than rely on or modify the developer's or CI runner's Git configuration.

Do not add another user-facing test mode without explicit agreement. New product and harness
scripts are discovered automatically. Keep `scripts/lint.py` discovery-based so
new test scripts cannot silently escape ShellCheck.

## Workflows and generated content

- Keep README.md focused on user-facing documentation. Do not link to
  ARCHITECTURE.md or CONTRIBUTING.md from README.md, whether by relative path
  or repository URL. Those guides remain repository-only and may link to one
  another. Keep README.md focused on the first development session and everyday
  use, with an early link for automation users. Detailed development, automation,
  and security guides live in docs/ and ship alongside README.md in the installed
  package. Keep shared contracts authoritative in one guide and link to them.
- Once `docs/image-compatibility.md` exists, update it alongside changes to
  development image requirements or how jailbox uses images. Keep it
  authoritative for current behavior, limitations and practical workarounds.
- Every change to `master`, human or automated, goes through a pull request.
  Automation writes only tags, GitHub Releases, and the data-only
  `compatibility` branch, which holds the compatibility history.
- Prepare dependency pin updates (editors, extensions, base images, and the
  Go series) on a developer checkout with `scripts/plan-updates.py` and
  `scripts/apply-updates.py`. Submit them like other changes so normal CI
  tests the commit. Releases use committed pins and stop if a tracked pin is
  outdated or its latest version cannot be verified.
- Every push to `dev` and every pull request runs lint, portable, runtime,
  matrix, editor (both VS Code and VSCodium), and relay, always with the full
  matrix. The macOS portable job is paused for these runs because hosted
  runners are often unavailable. Keep its code and run it for releases.
  Merging into `master` adds no post-merge run. The matrix runs as eight CI
  shards, and a final coverage job proves from every shard's logs that they
  ran the complete matrix. Relay runs as two shards. Auto-merge is limited to verified
  Dependabot patch/minor GitHub Actions updates after all six gates pass; major
  updates require manual review. Enforce the combined PR gates status and an
  up-to-date branch in GitHub branch protection or rulesets, without bypasses.
  Configure these requirements before removing post-merge checks or activating
  auto-merge.
- Releases use all six gates, always with the
  full matrix: lint, portable (including macOS), runtime, matrix, editor, relay. The daily check
  of the newest release runs only the editor gate, from that release's
  `tests/ci/editor-gate.py`.
  Run fresh gates on the exact release commit with the Go version used to
  build the package.
  Always build and validate the versioned release package before publication.
  Runtime and matrix are independent jobs with no duplicated assertions.
- Keep shared gate implementation in `.github/workflows/test-gates.yml`; caller
  workflows should pass inputs instead of duplicating test jobs.
- Run `python3 scripts/gen-tested-matrix.py --check` after changing tested versions or
  matrix inputs; the portable gate also performs this check.
- Changes to `src/internal/configapi/` affect release-version selection. Review the
  generated public API diff and documentation when changing config keys or CLI
  flags.

The path policy set at launch decides which changes need host approval before
publication. Defer those changes as described under "User interaction". When
the policy lets `.github/workflows` and `src/jailbox` through without approval,
commit them normally and list them at handoff. The maintainer reviews them
before release and before running `src/jailbox` on the host.

When a protected path is actually mounted read-only, do not bypass that protection. Write the replacement
beside the original in the repository as `<original-name>.new`, matching the
original's mode, and tell the user to rename it over the original; the user
performs that rename, never an agent. If the destination directory is also
read-only, put `<original-name>.new` at the repository root and state its intended
destination; the user will move it into place. Use this fallback instead of
creating a patch solely because adjacent replacements cannot be written.
Do not leave the replacement in a
temporary directory outside the tree, and never stage or commit a `.new` file.
Verify the replacement before handing it over — at minimum a syntax check, and
the dev gate and affected suites against a copied tree that already carries the change — and
state in the handoff that the rename is still outstanding and what breaks until
it happens.

## Plan authoring

- Place new supporting surveys, investigation findings and design analyses in
  `plans/research/`. Keep active numbered tasks in `plans/` and completed
  plans in `plans/archive/`.
- In new or revised plan text, keep each paragraph on one source line and let the editor wrap it for display. This includes paragraphs in list items and blockquotes. Preserve line breaks required by Markdown structure and code examples.
- A request to write a plan authorizes recording the agreed design, not
  silently settling additional design choices. Before adding requirements for
  configuration locations, public interfaces, trust restrictions, execution
  behavior, or other consequential details that the discussion has not settled,
  explain the concrete need and tradeoff in plain language and obtain agreement
  from the user or another human developer responsible for the work. Present
  choices for approval outside the plan; do not write an unapproved choice as
  settled intent or hide it in implementation guidance. Leave routine internal
  mechanisms to the implementer when they do not change the agreed contract.
- Write the shortest plan that preserves the agreed intent, constraints,
  acceptance criteria, migrations, rationale and material evidence. State each
  requirement once; include only detail an implementer would otherwise miss.
  Avoid exhaustive edge-case lists and routine implementation steps; required
  structure need not be long. Summarize experiments by results and limits.
  After each revision, remove repetition; simplifications should normally
  shorten the plan, not accumulate explanations.
- Record the rationale for every important design decision in a numbered
  "Design rationale" section at the end of the implementation detail part.
  Reference the relevant rationale number next to each decision. Explain why
  the choice was made, its tradeoff, and any significant alternatives rejected;
  distinguish evidence from assumptions. Keep these entries concise and do
  not restate requirements or turn rationale into additional specifications.
- New plans must use numbers not already used by active or archived plans.
  Check both inventories before assigning a number; preserve filename
  implementation order with an unused number or dotted insertion number.
  Number reuse predating this rule is grandfathered; do not renumber existing
  plans solely to remove that reuse.
- Archived plans record completed implementation work. Do not edit them to
  reflect later decisions or handoff changes; record those changes in active
  plans. Links in archived plans may go stale. Do not keep files or symlinks
  solely to preserve those links. Ruff may reformat Python code examples in them. When transferring a handoff from an archived plan, document its
  original assignment and new ownership in the active transferring and
  receiving plans.
- When editing plans, minimize the diff without sacrificing correctness,
  clarity, or completeness. Preserve existing wording and structure wherever
  they still serve the final design; prefer targeted changes over broad
  rewrites. When restructuring is needed, move existing text with minimal
  rewording and limit other edits to what the requested change requires.
- Follow the release boundary declared by each series. Release only after
  all plans in that release are implemented and all six test gates pass.
  Work may depend on later plans in the same release when dependencies
  and remaining integration are tracked and all test gates continue to pass.
  Do not require temporary compatibility behavior solely for unreleased
  intermediate states. Assess the release as a whole.
- Record every load-bearing dependency on a future plan at both ends. The
  originating plan identifies the dependency; the receiving plan explicitly
  assigns its implementer the required integration and verification, including
  acceptance criteria. A forward reference alone does not transfer ownership.
- Write plans as final, settled implementation documents. If the user's intent
  is unclear, ask before writing the plan; do not put unresolved approval
  questions, speculative alternatives, or requests for decisions into it.
- Organize every plan in two parts, a broad intent part and an implementation
  detail part, and place every other section under whichever of the two it
  belongs to, so an implementer can tell at a glance what binds them. The
  intent part states precisely what must become true and why, and carries
  observable behavior, external contracts, security invariants, ordering
  constraints, acceptance criteria, and non-goals; that is the plan's job and
  the implementer must respect it. The detail part carries how to build the
  thing, which is the implementer's, and is guidance under the rule below, so
  the implementer keeps room to choose mechanisms. Precision belongs in what
  the plan requires, not in how the requirement is met. This shapes plans you
  write or substantially revise; do not restructure an existing flat plan for
  its own sake.
- Numbered investigation and prototype tasks may use a structure suited to
  the investigation instead of the two-part layout and numbered "Design
  rationale", provided they define their scope, success criteria and
  deliverables. All other plan rules still apply.
- Specify an internal detail only where it is load-bearing: an exact byte
  format or record schema another implementation must reproduce, a value
  grammar or validation rule carrying a security boundary, or an ordering
  constraint that prevents a broken intermediate state. Everything else —
  helper and variable names, module structure, state choreography, shell
  technique, test fixture construction — belongs to the implementer. When in
  doubt, state the property the implementer must achieve and let them choose
  the mechanism.
- Name existing symbols and files only where the plan removes or migrates
  them, since that is knowledge about the current repository an implementer
  cannot derive from intent; verify each such name against the tree as you
  write it. Naming symbols the plan creates is not required and tends to go
  stale; where a plan carries such detail anyway, it is guidance under the
  rule below.
- Treat implementation detail in a plan as guidance, never as a specification
  to transcribe. Where a plan names functions, modules, techniques, or an
  ordered procedure, that records one design someone thought through, not the
  only acceptable one. The implementer carries an affirmative duty to build
  the best design they can see: adopt the plan's suggestion where it really is
  the best available option, and improve on it where it is not, provided the
  result satisfies the complete contract, the acceptance criteria, and this
  file's module ownership rules. Improving on the plan needs no amendment;
  changing an external surface does.
- Check a plan's detail against the tree before following it. Plans are
  written ahead of the code and their internal prescriptions go stale as the
  repository moves. Where detail has gone stale, or is simply worse than what
  you can see from inside the work, follow the intent and report the
  divergence in your handoff rather than reproducing the plan literally.
- Before implementing a plan that belongs to a numbered series, read that
  series' umbrella plan first — the one whose number the members extend. It
  carries the ordering, layer ownership, and external-surface decisions that
  bind every member, and the members do not repeat them.
- When revising a plan removes or replaces earlier behavior, rewrite the
  affected passages as though the superseded material had never been present.
  Do not retain history about the discarded direction or statements that the
  plan will not implement it.
- Distinguish discarded plan text from existing implementation artifacts. When
  the current code, public API, tests, or documentation still contains behavior
  replaced by the plan, include explicit migration or removal steps and name
  the affected symbols and files. A final plan must describe all work required
  to move the repository from its current state to the planned state. That
  completeness is about outcomes and removals, not about enumerating the
  construction steps the implementer will choose.
- When you finish implementing a plan, move it into `plans/archive/` (with
  `git mv`) as part of the same work, without waiting to be asked. Archiving
  does not authorize a commit. At archive time, end the plan with a
  short implementation report: the result and departures from the plan, each
  review finding and how it was resolved, how the reviewers reached agreement,
  the user's decisions, and the checks and their limits. Preserve the original
  plan and keep review transcripts and CI logs out.
- Whenever the user gives a new standing instruction about how agents should
  work in this repository, update this `AGENTS.md` in the same change so later
  sessions inherit it.
- Do not cite a plan document from `AGENTS.md`. Plans are ephemeral and are
  archived once implemented; every instruction here must stand on its own.
- When one plan references another, use the bare filename (or plan number)
  without a `plans/` or `archive/` prefix: the number identifies the plan,
  and prefix-free references do not need rewriting when a plan is archived.
- Plan filenames must sort in implementation order. When a plan's place in the
  order changes, rename it so its number reflects the new order — dotted
  insertion numbers (the 03.1.1 style) are the precedent — and update its
  title heading and every cross-reference. Never leave the old number and
  describe the ordering exception in prose instead.
- When something is removed or corrected, describe how things work now. Add
  a prohibition or a test for its absence only when it could plausibly return
  and cause harm.
- Do not reintroduce terminology from retired directions into active
  documents (for example "JailIDE" from the deferred repository split). Refer
  to archived plans neutrally, by number and `plans/archive/` location; the
  old names may remain inside the archive and the rationale documents that
  describe that era.

## User interaction

- In the first message to each plan's implementer, tell it that it is only
  the implementer and must not start other agents. It writes changes and
  reports sandbox limits. The lead and the Claude reviewer handle checks
  and review. This role assignment takes precedence over general instructions
  to run checks. The lead handles archiving and Git operations.
- The `implement` skill names the agent and model that implement and review new
  runs, whichever agent leads. Keep them easy to change in one place. They
  continue until they agree. Keep the selected agents and models throughout
  each run, including resumes, usage limits and CI fixes. Report important
  choices even when both agents agree. Preserve the review history and
  resume interrupted work from verified checkpoints. Only material findings should block acceptance.
- Within authorized work, keep moving when a choice is easy to reverse or
  can safely wait. Use the simplest provisional option or defer the choice
  if nothing depends on it. Keep a decision log in the work notes and share
  it at handoff. Record the choice, reason, tradeoff and when to revisit it.
  Distinguish agent choices from the user's answers.
- Ask before a choice, or its effect on later work, becomes hard to reverse.
  A reversible choice does not need an answer just because later work uses it. Recheck provisional choices before later work relies on them.
  This discretion never overrides explicit permission requirements, user
  instructions or scope. Stop only when a required decision, permission or
  genuine blocker leaves no independent work.
- Apply the same rule to files that need host review. Do not reject a better
  design because it changes them. Defer that change when the rest works without
  it and it is easy to add later. Log it with a saved patch for the user. Never
  publish it without approval.
- When working through a list of decisions, start the next discussion in
  the same reply once a decision is settled. Do not wait for a separate
  request to continue.
- Keep changes within what the user explicitly requested. If an additional
  improvement seems useful but was not requested, explain it and ask before
  implementing it. Do not bundle optional cleanup, logging, features, or other
  improvements into the requested work without approval.
- Use simple terms and keep replies and repository documents direct and to the
  point. Be as short as possible without losing relevant details or clarity.
  Avoid repetition.
- Explain technical work as if the reader is unfamiliar with the code and its
  terminology. Start with what happens, why it matters, and what the change
  does, using everyday words and concrete examples. For example, say "each
  command erases the previous command's log" instead of "command evidence is
  overwritten", and "a diary of when workers build or delete images" instead
  of "mutation audit". If a technical term is needed, explain it on first use.
  Use this style in all replies, progress updates, and repository prose, without
  waiting for the user to ask for a simpler explanation. Include implementation
  names and details only when they help the reader understand or act. Prefer a
  few clear sentences over a shorter sentence packed with technical terms.
- After the plain-language explanation, add a separate "Technical summary"
  section with a compact, dense account using precise technical terms and
  relevant implementation details. Keep the plain-language explanation
  self-contained so the reader can skip the technical section.
- Print repository paths relative to the repository root in human-readable
  logs, including captured command output and CI logs. Preserve actual command
  arguments and machine-readable records; display formatting must not change
  filesystem operations or protocol data.
- Optimize the cost of reaching a result as well as the result itself. Start
  performance investigations with existing evidence and short, representative
  samples. Do not ask the user to run exhaustive suites for initial measurements
  when a sample can answer the question. Use repeats to assess confidence, state
  the limits of sample evidence, and respect the user's requested validation scope.
- For resource-efficiency experiments, identify the variable being tested before
  asking for a run. Tune CPU/RAM per worker with concurrency held fixed; worker
  count alone does not measure worker resource needs. Account for the complete
  worker workload, and distinguish measured usage from enforced limits and
  scheduling allowances.
- When proposing options or changes for approval, print a plain numbered list
  in the reply and let the user answer by number. Do not use interactive
  question menus or selection widgets. Keep each proposal self-contained
  enough to approve or reject independently. Pause only the work that
  depends on the user's answer. While waiting, continue authorized work
  that remains valid under any answer. Never treat silence as approval.
- Standing instructions from the user belong in this file, not in any
  tool-private memory or settings, so that every AI tool used on this
  repository inherits them. Likewise, keep skills in `.agents/skills/`, worded
  for any AI tool; a tool needing its own location gets only a link to them.

## Handoff expectations

Summarize the behavioral result, list the local checks actually run and the CI
gates the change still depends on, identify anything
that could not be verified, and mention remaining worktree files relevant to the
task. Do not report a gate as passing when only part of it ran.
