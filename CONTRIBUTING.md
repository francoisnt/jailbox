# Contributing to jailbox

Start with [Understanding jailbox](ARCHITECTURE.md) for the lifecycle,
core/frontend responsibilities, security concepts, testing strategy, and
glossary.

## Repository layout

```text
.
├── go.mod                   # Go module for all three programs
├── cmd/
│   ├── jailbox/             # Human command and project templates
│   ├── jailcore/            # Machine command and image files
│   └── jailbox-container/   # Container program
├── internal/                # Shared packages and Go maintenance commands
├── install.sh               # Checkout and release installer
├── scripts/                 # Repository tooling (lint, release, tarball)
├── tests/                   # Unit, integration, and e2e tests
└── README.md
```

Run `just build` before using the checkout CLI as
`bin/jailbox`. On the host it builds with the same official Go image referenced
by the root `Containerfile`, checked against the series in `go.mod`;
inside jailbox it uses the development image's Go.
Add the checkout's `bin/` to your path with `export PATH="$PWD/bin:$PATH"`
so Git finds the matching helper for `git fetch jailbox`.
Use `bin/jailcore` for environment-driven callers. Rebuild after changing Go
code, image files or project templates. The build writes to the ignored
`bin/` directory. Release and source installations link directly to the
two programs. The Git helper link also points to `jailcore`.

`bash install.sh` automatically builds a checkout
if the recorded inputs or outputs have changed. Checking those inputs requires
`sort -z` on the build host. Test and release tooling
selects local Go explicitly (`--local`, `--check-platforms`, or `--release`).
Releases package the runtime files and
platform binaries with `README.md`, `LICENSE`, and `docs/`.

A fresh checkout needs `just build` before `go build ./...`, `go vet ./...`
or `go test ./...` at the root. The script first builds the two Linux
container programs and renders the pinned image files. Go embeds these
inputs from ignored `_assets/` directories. Missing inputs stop compilation.
Direct Go builds can embed stale files, so repeat `just build` after changes. Each program
keeps private packages in its own `internal/` directory.
Repository scripts stay under `scripts/`, Go maintenance commands under
`internal/cmd/` or the package they print, and test suites under `tests/`.
Implement image setup, startup and session or proxy checks
in `cmd/jailbox-container/internal/`. Both images use `cmd/jailbox-container` built by
`scripts/build-programs.sh`. The wrapper follows the development image's
architecture and the proxy follows the Podman engine. Keep test-only editor
preferences in `tests/fixtures/editor-smoke/`. The frontend uses HuJSON to
preserve editor preferences and comments.

Setup installs the compiled container program and the image's recorded
environment under `/usr/local/lib/jailbox/`.

Both host programs import `internal/configapi/`. Declare keys and defaults,
commands and flags for each executable, machine output fields, reader rules and
review results there. Keep the package self-contained so a past release can
print its declarations offline. To see the versioned JSON, run
`go run ./internal/configapi/cmd/print`. Keep command handlers,
option targets and configuration mappings complete. After changing a command
or its help, run `python3 scripts/lib/public_api.py --write` to refresh
`docs/automation.md`. The portable gate runs `--check` and checks every key
and its non-empty default against the table in `docs/development.md`.

Run `python3 scripts/gen_tested_matrix.py --write` to refresh the tested
versions in that guide. After changing base image pins in `versions.env`,
run `just build` to refresh the embedded proxy and starter Containerfiles. The build reads the pins as data. Keep the
placeholders in the source templates.

Keep the standalone installer and the release workflow's install jobs in sync with
`scripts/release-platforms.txt`, which drives builds and package validation.

Mark lifecycle commands in `Public.Jailcore`. The matrix reads this membership
from the printed declarations independently of the shard logs.
Each lifecycle command also needs a test contract and fault scenarios in
`tests/lib/lifecycle/contracts.py`. Contracts define state outcomes, recovery,
and independent required operations; share one only for equivalent behavior.
Scheduling fails for missing mappings or unsupported scenarios. Individual
interruption points continue to come from healthy execution traces.
The matrix covers selected tool-call boundaries, not every internal write,
image build/pull step, rollback step, or possible timing interaction. Restart
and plain-network scenarios target their distinct operations; proxy-file
publication and recovery are additionally checked in portable unit tests.

## Linting and tests

### Development and merge checks

Push ongoing work to `dev`. Open a PR from `dev` into `master` when the
batch is ready. Use a merge commit so Git records which `dev` commits landed.

Every push to `dev` and every PR runs lint, portable, runtime, matrix, both
editor variants, and relay through the shared gate workflow, including the full
lifecycle matrix. Pushes to `dev` also start the
separate `macOS Checks` workflow. Hosted macOS runners are often unavailable, so
it does not affect `PR gates`; only releases require it to pass. The `PR gates` check succeeds only when all six gates succeed. If
`master` advances, update the PR branch and let the gates pass again before
merging. The merge into `master` adds no post-merge run.

### Dependabot merge policy

Verified patch/minor GitHub Actions updates can enable squash auto-merge after
the gates pass. Major updates and missing or unknown update metadata require
manual review. The merge job uses Dependabot's verified metadata and
`gh pr merge --auto`, without checking out or executing PR code. The merge
command requires the PR head to match the tested revision.

Configure GitHub's merge requirements before activating the automation:

1. In Settings → General → Pull Requests, enable squash merging and auto-merge.
2. Add or update branch protection or an active ruleset for `master`: require
   a pull request, require the GitHub Actions check `PR gates` to pass, and
   require branches to be up to date before merging. Apply the rules to
   administrators too, without bypasses. Preserve existing checks and reviews.
   Run the PR workflow once if `PR gates` is missing from the check picker.
3. Set the repository Actions variable `DEPENDABOT_AUTO_MERGE` to `true`.

GitHub enforces required checks, branch freshness, and reviews; the workflow
does not duplicate those settings or approve PRs. Actions are pinned to commit
SHAs with exact release-version comments that Dependabot updates together, so
verified patch and minor updates can qualify for the existing auto-merge policy.

### Dependency updates

Dependabot opens PRs for GitHub Actions, Go modules, and the Node test image
tag. Prepare editor, extension, base-image, and Go series updates locally with
`just update` from a clean checkout. It looks up and applies every available
update in one operation. The scripts require Git, Bash 3.2 or newer, curl, and
Python 3. A failed lookup stops the update before any files change.
The updater checks for staged and unstaged edits to the pins and generated
files. If regeneration or verification fails, it restores those files from
the Git index.

To apply a single update, list the available versions and pass one line to
`scripts/apply_updates.py`:

```bash
python3 scripts/plan_updates.py
python3 scripts/apply_updates.py BASE_IMAGE_DEBIAN=debian:13
git diff
```

For VSCodium, pass both assignments from its line so the desktop and server
stay together. The script updates the pins and regenerates the affected files.
Review and commit each update through the usual workflow. CI runs all six
gates on the commit. Alpine is the base of the egress proxy and Debian is the
default for `jailbox init`. Fedora provides test coverage.

The daily published-release editor check tests the newest release with the
newest editors. Releases through `v0.5.2` predate this check. Each newer tag
must provide `tests/ci/editor_gate.py`. Setup and test run separately for VS Code
and VSCodium. Only a failing test triggers a second run. A setup error or a
successful retry leaves that combination eligible for the next daily check.
The check and each release record their results in `releases.csv`
on the data-only `compatibility` branch, never on `master`, so that branch
must accept pushes from GitHub Actions. The check opens an issue for a
repeated test failure or an unsupported Go series. Releases build and test with their committed pins. A release stops if a
tracked dependency has a newer version or its latest version cannot be
verified. It also checks the VSCodium build commit against the published
package. Run `python3 scripts/plan_updates.py --check` locally before requesting
a release.

### Local checks

Use `tests/run dev` during editing: Go formatting, vet for Linux and macOS,
native Go unit tests, builds for all supported core and container targets,
Windows shared-package compilation,
syntax, worktree ShellCheck, Ruff, generated-file checks, and the fast product and
harness suites. Add affected suites explicitly, for example
`tests/run dev bundle_install exec` (names may include `.py`). The extra suites run
once alongside the defaults, under the same resource limits and scheduling
as portable. All suite directories are discovered automatically; only the
explicit entries in `tests/lib/dev-exclude.txt` are omitted by default.
Use the current filename in that list. Go tests run fresh on
every invocation because they can depend on tools and files outside Go's cache.

Development checks report **partial coverage**. They omit full ShellCheck,
distribution checks, and expensive CLI/infrastructure suites. Run affected
suites even when excluded from the defaults. CI runs full portable; local full
portable runs are reserved for explicit requests or a specific failure or coverage
gap. Applicable runtime, matrix, editor, and relay gates remain required. CI and the
no-argument `tests/run` run the same acceptance gates; `dev` is not part
of that sequence.

Worktree ShellCheck checks the current contents of staged, unstaged, and
untracked shell files, skipping deleted files and ignored untracked files.
Run it separately with `python3 scripts/lint.py --worktree`. A clean worktree has
no files to check; committed changes are covered by CI. CI also checks the full
entrypoint and its sourced files together.

Test ownership follows the behavior being asserted. The editor gate covers
real editor integration and relies on public core readiness checks. Runtime
and matrix own core SSH, networking, proxy enforcement, and sandbox-security
assertions; do not repeat those checks in editor tests. Portable combines
frontend contracts, core contracts, and shared declaration, boundary,
packaging, and installation checks in one gate.
Relay owns end-to-end Git relay interaction between the host, sandbox and Git
servers. Matrix keeps relay lifecycle and interruption checks, editor keeps
relay behavior inside both editors, and portable keeps the Go relay transport
and policy tests.

Bash 3.2 is enough for host
scripts, including the installer and checkout build. Checkout installation
needs neither Go nor Python on the host. The Linux checkout check with
Bash 3.2.39 covered local Go and a simulated Podman build. Real Podman
installation runs in Linux runtime CI. Release jobs exercise the system
shell on macOS.

The macOS portable gate uses Homebrew coreutils for `sort -z`. Run
`python3 tests/ci/setup.py portable` to install the test dependencies.
For local runs, put the coreutils `libexec/gnubin` directory on `PATH`.
For a local Mac with virtualization available, `python3 tests/ci/setup.py macos`
also prepares a Podman machine. Add `--with-editors` to install the current
Homebrew editors and extensions. Linux CI uses `python3 tests/ci/setup.py linux`
and installs the pinned versions when the editor gate requests them.

Releases run the portable gate and native installation checks on macOS. Pushes
to `dev` and to `macos/` branches run only the macOS portable gate in `macOS Checks`
and report every failing suite instead of stopping at the first. A job cancelled
without a runner means the commit was not tested on macOS. Pull requests skip
macOS. Use a `macos/` branch to test a fix before it reaches `dev`, and delete the
branch afterwards. To check another branch, start the Test Gates workflow manually
with `run_macos` enabled, its default. Engine and transport doubles in those
tests verify contracts, not real Podman Machine integration. Runtime, matrix,
editor, and relay CI jobs run on Linux. Unlike Linux hosts, Macs need a Linux VM to
run Podman containers. GitHub's hosted ARM Mac runners are already VMs and
cannot start that additional VM. We do not yet have a dedicated Apple Silicon
runtime CI host.
The project currently has no recorded Apple Silicon runtime verification.

Before claiming Mac runtime coverage, record the exact checks performed, date,
source revision, macOS version, architecture, Podman client/server versions,
image digests, and editor/extension versions where applicable. State which
behaviors were verified and which remain untested. A manual smoke result must
not be described as a passing full runtime, matrix, editor, or relay gate. Keep the
README coverage statement consistent with that evidence.

Run `tests/run` directly. The runner uses Python 3 for every gate.
The gates also use Python for bounded pseudoterminal
tests, proof extension packaging and Git server fixtures.
CI setup uses the runner’s Python 3. The gates also use the latest Go release of
the `go.mod` series for formatting, analysis, tests, and helper builds. Runtime binaries ship
with each release.

In Linux CI, portable verifies the Git 2.34.0 source checksum,
builds Git in a temporary directory and runs the relay and review tests with
the Go test cache disabled. Its log separates download, compilation and each
test run.
Portable suites, runtime stages, editor stages, and the lifecycle
matrix share resource detection and a Python worker pool. Worker counts adapt to available CPUs and memory,
including Linux affinity/cgroup limits and macOS available-page estimates.
Unknown resource data selects one worker; all pools have a ceiling of 16.
Portable suites budget one CPU and 256 MiB per worker with 512 MiB reserved. The matrix retains
its two-CPU/2-GiB allowance and 1-GiB reserve. Runtime stages use the same
allowance; editor stages budget two CPUs and 4 GiB with a 1-GiB reserve. Runtime
and editor allowances are conservative starting estimates pending measurements
on a Podman host, including build processes, containers, and editor descendants.
These are scheduling estimates,
not enforced limits. Sampled complete unit-suite process trees
peaked at 16–35 MiB. Larger or changed workloads may require revisiting these
allowances.

Each `tests/run` invocation groups its logs under one
`testlog/<date-time>/` directory. The name uses UTC with milliseconds,
for example `2026-10-08_02-00-37.123Z`. Gate and suite folders sit underneath it,
for example `matrix/lifecycle/worker-1/running.up/`.
`tests/run runtime matrix` runs those gates in the given order under the same
run directory; `tests/run` groups all six gates there. Direct integration
scripts also create dated run directories. Earlier logs stay in place.

Editor runs retain each launch's stdout/stderr and native trace logs under
`editor/editor/<stage>.host-editor/launch.*/` in that run directory. The stage
log records graceful and forced shutdowns, remaining process IDs, and attachment
timeouts. A new launch waits for the previous editor processes to exit.
On a Linux host with Podman, VSCodium, Remote SSH, and a display (or Xvfb), rerun
only the Alpine scenario with:

```bash
tests/integration/wrapper_images.py --prepare-only alpine
JAILBOX_EDITOR=codium tests/e2e/editor_smoke.py alpine
```

This covers one image with one editor.

### Where shell still runs

- `install.sh`, `scripts/build-programs.sh` and `scripts/go-series.sh`
  install or build native programs before
  Python or Go is available on the host. Python calls the same Go series
  reader so the checkout and CI agree.
- The optional `scripts/setup-home.sh` runs the upstream installer in a
  development home without assuming Python is installed.
- `tests/lib/sandbox/`, `tests/lib/editor/*.sh` and `tests/e2e/editor-validate.sh`
  run inside test images. They check shell startup, mounts, proxy settings,
  editor tasks and remote logs, and install the test extension and cache.
  Image builds and short SSH probes use the image’s own commands.
- Shell fixtures in `tests/fixtures/` exercise login profiles, home setup
  and binary input, SSH server arguments and editor SSH cancellation,
  detached children, relay checkout snapshots and relay disconnection.
  Inline shell fragments supply test commands, hooks and executable stand-ins.
- Workflow steps and `just` recipes launch commands, pass arguments and
  report outcomes to Actions. Python owns the current release and scheduling rules.

ShellCheck and syntax checks cover `install.sh` and discover scripts under
`cmd/`, `internal/`, `scripts/` and
`tests/`. They recognize Bash and POSIX sh shebangs even on files without
extensions. Other `.sh` files default to Bash.
Packaging uses the same syntax checks for the source and tooling trees.

Run full ShellCheck with `python3 scripts/lint.py`. It validates shell
selection first, then checks each group of files with the same options in
turn. A failure in one group still leaves diagnostics from all other groups
visible. Both lint and dev run Ruff on every Python file.
`ruff.toml` enables only bug-finding rules (Pyflakes and syntax errors), and
both also require Ruff's formatting with 100-character lines. Run
`ruff format` to fix formatting. ShellCheck and Ruff are static
analysis, so CI runs the lint gate once on Linux rather than in every portable
environment. Ruff also checks the extensionless Python runner `tests/run`.

Portable runs generated-file checks, pooled suites, exclusive suites, and
distribution in that order. Product tests in `tests/unit/` run in a bounded
worker pool, with separate logs and timings under `testlog/<date-time>/portable/suites`. They
must isolate mutable fixtures and avoid shared paths, ports, and external
effects. Tests of runners, fixtures, observers, and scheduling belong in
`tests/harness/parallel/` and share the product worker pool. Suites that cannot
safely share the pool belong in `tests/harness/exclusive/`; these run individually
after the pool drains. Each exclusive suite must explain its concrete constraint
in a comment.
The runner discovers `.py` files directly in these directories and runs them
with isolated Python 3. Use lowercase Python module names with underscores.
A `.sh` suite fails discovery. Keep helpers in `tests/lib/`.
Names without extensions must be unique across all three directories so development commands
remain unambiguous. Distribution remains sequential because it writes fixed
release-artifact paths. A failed suite stops new
scheduling, joins active suites, and prevents subsequent gate phases.
`JAILBOX_TEST_KEEP_GOING=true`, set by `macOS Checks`, runs the remaining
suites before failing. Nested
auto-sized tools inherit `JAILBOX_TEST_JOB_LIMIT=1`; that test-only variable can
also cap portable, runtime, or editor concurrency for diagnosis without changing gate modes.

Runtime and editor keep image preparation before dependent tests. Their stage
runners use the shared pool, report compact progress, and retain per-stage logs,
statuses, worker counts, and timings in the reported log directory. All worker
logs carry UTC capture timestamps, including portable suites.
The console uses one coordinator: matrix case results are labelled and streamed,
runtime/editor phase changes are labelled, and failure diagnostics stay grouped.
Portable successes print one result per suite; their full transcripts remain in
saved logs. Interactive progress stays below results with its timestamp; redirected
and CI output prints periodic progress records without cursor controls. GitHub
Actions additionally groups task transcripts and receives a gate summary table.
Every gate uploads its detailed logs. The `tests/run` console abbreviates timestamps
to UTC time after printing the date; saved logs retain the full date and time. Runtime stages also write `<stage>.phases` records
(`phase|elapsed-seconds|exit-status`) covering preparation, launch, assertions,
recovery, and cleanup. These timings include the whole phase, not just CPU work.
Stopped and missing proxy recovery run in the lifecycle matrix; runtime owns
proxy enforcement and frontend launch integration.
SSH forwarding is exercised through the CLI-created sandbox in headless tests;
wrapper contract tests focus on image hardening and startup. VSCodium remote
server bootstrap and attachment, including Alpine, belong to the editor gate.
Portable tests cover simulated failures, declaration propagation, packaging,
and test-harness regressions; matrix tests cover real engine state transitions
and interruption cleanup. Similar assertions at those boundaries are intentional:
a simulated engine cannot establish real resource behavior, and a working SSH
session cannot establish editor task inheritance. Each gate prepares its own
required images so it remains independently runnable.
The full terminal exit-status and direct-signal sequence runs once per runtime
distribution. The later filtered-frontend check retains real login startup,
proxy environment, customization, and changed-policy refusal without repeating
the baseline attachment or terminal mechanics. All selected
stages are attempted and any crash or assertion failure fails the gate. Editor
workers retain their slot through teardown; a file lock serializes writes to each editor archive. Debian contract checks still build from restrictive input permissions;
preparation then retains a normally built `jailbox-wrapper-debian` tag so later
CLI builds can reuse its layers through project cleanup. Preparation-only runs
use normal inputs directly. Runtime and editor fixture allocation reserves SSH ports across each
run, including intervals when stop/reopen tests leave them unbound. Each worker runs in its own process group and registers for cleanup before starting work. Cancellation joins workers before the coordinator releases shared state.

```bash
tests/run            # Every gate in order
tests/run lint       # Full ShellCheck, Ruff, gofmt and go vet
tests/run portable   # Product/harness tests, packaging, installer lifecycle
tests/run runtime    # Checkout installation, container security and headless CLI behavior (Podman)
tests/run matrix     # Full lifecycle state and interruption matrix (Linux + Podman)
tests/run editor     # Real Remote SSH editor behavior (Podman + GUI/xvfb)
tests/run relay      # End-to-end Git relay with SSH and HTTPS servers (Linux + Podman)
```

For a specific editor, run `JAILBOX_EDITOR=code tests/run editor` or use
`codium`. This is a test-harness selector: fixtures write the chosen editor to
file `EDITOR`.

The six gates are independent, self-contained quality gates. Naming no gate
runs all six in order and stops at the first failing suite; it checks every
gate's prerequisites before the first suite, so a missing Podman, editor or
relay prerequisite fails immediately rather than after the earlier gates.
Pushes to `dev`, pull requests, and releases run all six gates. The daily check of the newest
release runs only the editor gate. Run `tests/run lint portable` before sending
a change, plus `tests/run runtime` when Podman is available.

Relay also requires host Git 2.34 or newer, `ssh`, `ssh-agent`, `ssh-add`,
`ssh-keygen` and OpenSSL. It prepares its own development and Git server
images and uses disposable credentials and repositories. It needs no host
SSH or web server, editor, or external Git provider. CI splits its cases over
two machines. `JAILBOX_RELAY_SHARD=INDEX/2` runs one share; without it, the
gate runs every case. Assign each new case a shard in `CASES` in
`tests/e2e/relay.py`, keeping the shares similar in length.

The full lifecycle matrix runs on `dev` pushes, PRs, and releases. Each run uses
eight shards on separate machines. `JAILBOX_LIFECYCLE_SHARD=INDEX/COUNT` runs
one share; jobs are spread by recorded job time, every job belongs to exactly
one shard, and each shard checks its own cases are complete. The longest
interruption sweeps (`PIECES` in `tests/lib/lifecycle/contracts.py`)
run as pieces that may land on different shards: each records its own trace and
takes one contiguous share of the selected steps. The pieces must record the
same operations in the same order (ignoring the project ID in worker resource names). Focused sweeps interrupt only some steps; `COVERED_BY`
names the sweep that interrupts the rest, and every skipped step must appear in
order in that sweep's trace. A complete local run checks both. In CI each shard
checks its own pieces, and a final `matrix coverage` job
(`tests/ci/check_matrix_coverage.py`) uses every shard's logs to check that
they completed the full job catalog and fixed cases from the tested checkout.
It derives interruption cases from the healthy traces, checks their completion
and compares split and focused sweeps across shards.
Run it locally with `tests/run matrix`; it prepares only the required Debian
images before running
`tests/integration/lifecycle_state.py`, a Linux constructed-state matrix using
the Debian test image and isolated process groups. It covers
damaged resources, refusal non-mutation, interrupted launch/cleanup, dependency-safe rollback, and actual recovery. The row runner lives in
`tests/lib/lifecycle/rows.py` and interruption checks in `tests/lib/lifecycle/faults.py`.
The shared observer checks status bytes, connection-info outcomes, exec execution/refusal
with binary stdin, and shell attachment/refusal with valid local TTYs for
constructed-state and targeted-failure fixtures. Discovered interruption sweeps
use status and full connection-info validation, retaining every recovery,
identity, data, and dependency assertion without repeating both transports.
The `new-ephemeral` sweep interrupts volume and development container
creation. Ephemeral `stop` interrupts volume and SSH state removal, and
ephemeral `--clean` interrupts volume removal. The `reset` sweep interrupts
persistent home, setup record and SSH removal. It shares stop's container and
network coverage.
Observation records include `full` or `readiness` as their trailing field.
The [core coverage inventory](tests/core-verification.md) maps the assertions
and their negative controls. Fault expectations come from independent surviving-resource and
live-service observations, never the attachment command's verdict.

The `running.up` case also checks 10 health variants including a writable root,
retained capabilities, missing no-new-privileges, the wrong clone source,
a read-only clone, an unexpected socket-path mount, an undeclared overlay,
unresponsive SSH, an unresponsive proxy, and an advisory upstream outage.
It executes stop/up recovery for required health failures and checks persistent
home retention. Full resource/filesystem/image comparisons are bounded to
40 observation points, independent of interruption count. Every connection,
exec, and shell observer also rejects mutation attempts. The bounded snapshots
include exec and shell, and `running.up` additionally verifies argv, working
directory, exit statuses, and independent concurrent attachments.
The recovered `missing-proxy.up` observation also verifies the command's proxy
environment and absence of an implicit login shell.

The deterministic 50- and 150-case samples cover every lifecycle command
except `reset`. Observations include connection, exec, and PTY shell validation;
`running.up` adds the transport and concurrency assertions described above.
Each SSH defect proves its own refusal and repaired baseline; explicit metadata
and key-content representatives supply the final relaunch proof. Group contracts
must match and their representative must be selected. `recovery-coverage` logs
these assignments. The full matrix runs standalone cleanup for missing SSH
files, symlinks, directories, FIFOs, and a directory with an unsafe mode.
The 150-case sample includes 14 standalone SSH cleanup cases absent from the full run.
Compare identical work or establish a fresh baseline. Measure fault groups separately. Samples remain partial coverage, never replacements
for the six gates.

Case labels separate constructed state/command cases, discovery traces,
targeted failures, and interruption cases numbered within each trace.
An interactive terminal shows one updating progress line beneath case output,
with completed/total counts by type and overall, clipped to the terminal width.
Redirected output, CI, and saved worker logs keep plain timestamped progress
records. Terminals with `TERM=dumb` use the same plain format. Totals marked `known` grow as traces discover interruption points;
they become final when all discovery cases complete. Case numbers are
catalog positions, so parallel workers can start them out of order.

The lifecycle suite automatically sizes its worker pool at startup using
process-available CPUs and Linux available memory, reduced by visible cgroup-v2
CPU quotas and memory headroom. It budgets two CPUs and 2 GiB per worker,
reserves 1 GiB of memory, and selects between one and 16 workers. These are
conservative scheduling estimates, not measured per-worker consumption or
memory reservations. Unknown memory or cgroup layouts fall back to one worker.
The startup log reports the selection and detected resources. The pool stays
fixed for the run. Each worker owns
its project, derived SSH port, resources, state directory and logs. A pool ledger
records each project's resources and all worker and command owners.
It reconstructs the state independently for each selected command in a claimed
row. Each interruption group discovers and tests its trace on the same worker.
Fixture reset removes mutable resources directly and retains derived
images for the build cache. Actual `--clean` cases still remove and verify image
names. Final image cleanup waits until all workers and their CLI owners stop.

Set `JAILBOX_LIFECYCLE_JOBS=1` for a serial comparison, or `=4` to measure four
workers (accepted range: 1–16). The suite retains every case at every worker
count. Each run writes sorted `completed-cases`, per-case `case-timings`, and
per-job `timings` files under its `testlog/<date-time>/matrix/lifecycle` directory. A full run also
writes `run-summary` with worker count, exit status, and elapsed seconds including
worker setup and final cleanup, excluding image preparation. It verifies
completed jobs and cases against the catalog and discovered fault points before
passing. Compare `completed-cases` between runs to check coverage as well as
elapsed time. Job history in `tests/lib/lifecycle/timings` starts slow jobs first
and balances shards; idle workers claim the next available job. Refresh it
from a CI run's `timings` file when jobs change noticeably; stale entries only
affect speed. `JAILBOX_LIFECYCLE_TIMINGS=/absolute/path/to/timings` uses other
history; with `/dev/null`, interruption groups start first, followed by the
inspection job and rows. History never changes which cases run.
After a worker fails, the other workers finish their current job and claim no
more, so a failing run reports quickly and fails as incomplete.
To measure a worker count on CI, dispatch the Test Gates workflow with
`lifecycle_jobs`; such runs record no release evidence.

For a short before/after performance comparison, prepare the Debian images once
and run the opt-in 50-case sample with a fixed worker count:

```bash
tests/integration/wrapper_images.py --prepare-only debian
JAILBOX_LIFECYCLE_JOBS=8 python3 tests/integration/lifecycle_state.py --sample-50
```

The sample selects the first 50 constructed state/command cases in declaration
order, including only the selected commands of the last row. It schedules those
rows in a fixed order, without timing-history reordering. Workers may finish them
in a different order. Each case retains its complete setup, assertions, recovery,
and cleanup. Discovery traces, interruption sweeps, and targeted fault scenarios
are outside this sample.
`tests/run matrix` runs the full matrix.

The `absent.stop` case requires status to remain `absent`: stopping a project
with no sandbox resources must not report a stopped container.

For a larger sample, use `--sample-150`. It runs the 144 constructed
state/command cases plus the six home-inspection failure cases. The inspection job starts first to
avoid leaving its longer workload until other workers finish. It retains the
same assertions and cleanup, and excludes discovery traces and interruption sweeps. The selection
fails explicitly if catalog changes no longer fit these 150 cases. Compare runs
with the same sample size; a 150-case run is not comparable to a 50-case run.

Save each run's log directory. Compare `completed-cases` to confirm identical
membership, `sample-summary` for worker count, exit status, and elapsed seconds
including worker setup and cleanup, and `case-timings` for individual cases.
Image preparation is outside the sample timing. Keep the worker count, host
resource limits, and image preparation the same for both versions. Run a warm-up
sample, then two measured samples per version; compare the spread as well as the
elapsed times. This measures this sample's speed, not the whole matrix's speed.

Failure injection uses the matrix build of jailcore and FIFO barriers. Each lifecycle
CLI process is registered in the existing exact-resource ledger before it can
mutate resources; the ledger lives outside the temporary fixture. Logs and
snapshots are retained under `testlog/<date-time>/matrix/lifecycle`. Permission-sensitive changes
should also be checked with `umask 0002`, alongside the usual `0022`.

All test-gate output and saved diagnostic logs carry UTC timestamps with
one-second resolution. Buffered stage logs retain their capture timestamps when
replayed. Gate summaries report elapsed seconds for each suite and the gate;
timestamped lifecycle `CASE` lines locate time spent constructing and exercising
each case. Machine-readable snapshots, fault-event records, and assertion inputs
retain their original formats. Timestamps indicate when output was read; tools
that buffer their own output can delay individual lines.

## Releases

Releases are initiated manually and gated in CI: `scripts/release.py`
previews the automatic version and allows a higher bump interactively or with
`--bump patch|minor|major`. It pushes an ephemeral request tag carrying that
minimum, the assessed Go version and any drafted highlights. The Release workflow re-selects the
version and prepares a draft with the notes and assets after validation.
Publishing the draft creates the version tag at the tested commit.
Each release runs lint, portable, runtime, the full matrix, both editors, and
relay on the exact release commit. The gates and versioned package build use the same Go
release. The workflow validates the package before publication and records the
tested versions, timestamp, and test-run link. The daily published-release
editor check has its own test history. See the [version compatibility policy](docs/automation.md#versions-and-releases).

Compare the engine version in the runtime job’s **Record runtime versions**
step with the [supported minimum](docs/development.md#requirements) before
release and when changing runners. If they differ, confirm the runtime gate
including filtered networking on the minimum before claiming coverage.
When updating editor pins, recheck their server scripts and native modules
against the [editor requirements](docs/image-compatibility.md#editor-requirements).

### Release requests

Use local Go from the series in `go.mod` for release tooling. The comparator
reads the previous release tag and the candidate commit, including the printer
from each Go revision. Unreadable declarations stop the release even with an
explicit bump.

Only when the previous tag is `v0.5.2`, the tools validate the candidate alone
and report the skipped comparison in the notes. Choose the bump explicitly.
Preview with `python3 scripts/release.py --dry-run --bump minor` for `v0.6.0`
and use the same bump for dispatch. In Actions select `minor` instead of `auto`.
Check the [migration notes](plans/research/v0.6.0-release-notes.md) against the
[saved comparison](plans/research/v0.6.0-interface-comparison.md).

The automatic minimum is a patch unless structural changes require more.
Before 1.0, breaking changes require a minor bump. From 1.0, additions require a
minor bump and breaking changes require a major bump. Review the draft and any
Codex advice before choosing. Check for newly invalid inputs, changed review
result meanings and assumptions about what older readers can ignore. The
comparison tracks command and flag membership per executable. Review changes
to accepted arguments manually and revisit automatic classification before
changing that syntax. A value label alone cannot establish what callers can pass. Raise the
minimum when those changes require it. Advice stays local and never sets the
version or enters the published notes. CI and `--print-version` skip Codex.

Commit reviewed highlights as UTF-8 Markdown in
`plans/research/vX.Y.Z-release-notes.md` for the chosen tag. Both the preview
and publication use that text from the release commit under **Highlights**.
The other sections are generated as usual. The draft size limit does not apply.
An empty or unreadable file stops the release. Raising the version at the
prompt shows a fresh preview for the final tag before confirmation.

Record the exact Go version used to build the candidate you assessed.
Check that the files to ship still match that candidate. Both request methods
start publication automatically once checks pass. For v0.6.0 choose one of these
after review.

1. From the clean, up-to-date default branch, run
   `python3 scripts/release.py --bump minor --assessed-go-version 1.N.P`
   (or `just release` with the same arguments). Replace `1.N.P` with the
   recorded version without the `go` prefix. Review the preview and confirm.
   `--yes` skips both prompts.
2. In Actions, run **Release** from the default branch. Choose `minor` for
   `bump` and enter the same exact version in `assessed_go_version`.

CI resolves the newest patch of the series in `go.mod` independently.
A missing, invalid or different assessed version stops the workflow before
the gates. If the patch changed, rebuild and repeat the affected assessment
with the new patch before requesting another release.

For versions without a reviewed file, Actions started manually uses Git
commit titles. Local requests can include a draft even with `--yes`.
To enable drafting, install the Codex CLI, sign in with `codex login`, and put
`codex` on your PATH. The release script prepares the Git context and runs
Codex once for highlights and optional bump advice with read-only access, low reasoning effort, and a 60-second limit.
Codex diagnostics and reported errors appear on stderr.
The script falls back to Git commit titles if Codex is unavailable or the
draft fails validation.

`just release --dry-run` uses the same bump selection and highlight drafting
as a local release, with verification marked pending. Previews and
`--print-version` need no assessed Go version. The preview stops before creating or
pushing a request tag. It uses local tags if the fetch fails, and falls back
to Git titles if Codex is unavailable. Use `--dry-run --yes` to skip the bump
prompt. `--print-version` prints only the chosen version.

Both methods take the higher of the automatic bump and any requested
minimum (`patch`, `minor` or `major`). Actions defaults to `auto`.
A major bump before 1.0 produces `v1.0.0`. Use `--first-major` or
`first_major` only before 1.0 and without an explicit bump.

Local requests use annotated tags named `release-request-<object-id>`,
`release-request-first-major-<object-id>`, or
`release-request-bump-<level>-<object-id>`. CI requires the original
annotation for the assessed version. Draft highlights apply only when the
previous release and tested commit match CI's selection.

To build and validate a release locally with Python 3 and the checkout's Go series, run
`python3 scripts/build_tarball.py v1.2.3` with the desired tag. To check the files
again, run `python3 scripts/validate_release.py v1.2.3 dist` with that same tag.

CI builds and validates all four platform archives and tests installation on
each native platform. It uploads the archives, their platform-specific
`latest` aliases, `install.sh`, and checksums to the draft. A failed upload
leaves the version untagged, and a retry replaces the draft. If writing
`releases.csv` fails after publication, rerun the failed reporting job.
Packaging stamps `install.sh` with the selected release version. The
standalone installer and the archive’s installer are identical and download
assets from that fixed release by default. The README’s latest URL selects the
installer; later releases do not change its download target. Unstamped source
streams default to latest; local checkout and extracted-bundle installs use
the local files. `JAILBOX_RELEASE_BASE_URL` remains an explicit override.
