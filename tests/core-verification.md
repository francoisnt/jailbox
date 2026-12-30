# Core resource verification

This inventory lists what the tests cover. Gate runs and handoffs record results.

Core commands compose resource observations and explicit operations. Resource
modules own detailed checks; compatibility and attachment modules coordinate
them. Inventory, launch compatibility, and attachment readiness are distinct:
`status` does not need healthy credentials, and recovery does not need valid
launch configuration. Go tests call production operations directly. Public CLI tests use the ordinary binary with [disposable tools](lib/cli_fixture.py). Convergence and setup tests use the matrix build for deterministic ports and publication failures. The wrapper suites compile [Go integration tests](../cmd/jailcore/internal/resources/wrapper_test.go) separately and run them against a recording engine in portable and real Podman in runtime. Neither build adds commands to jailcore.

Machine tests call `bin/jailcore` directly. The frontend suites separately cover file composition, consent, the workspace check on creation, reuse and resume, and terminal attachment after editor failure. See [frontend verification](frontend-verification.md). The lifecycle matrix exercises the declared core operations.

[Lifecycle tests](../cmd/jailcore/internal/commands/lifecycle_test.go) check that a failed survivor inspection keeps credentials and dependencies (TestRollbackUnknownSurvivor). TestEgressFailureOrder covers external network creation, proxy policy writes, partial proxy launch and failed restart. TestFailedDrain blocks forwarding publication and preserves the clone on rollback. TestForwardingWait checks fresh challenges, late readiness, cancellation, timeout and invalid replies. TestRelayProofInSession checks the challenge in the SSH request and refuses a wrong response.

`TestLaunchPortSelection` reserves every candidate through the test Podman engine and checks that launch reports exhaustion. `TestLaunchRechecksProtectedPath` substitutes a symlink after the initial check and verifies that launch stops before publishing rules or creating the container. `TestValidationAdvice` checks recovery advice for each kind of failure. `TestAttachmentChecksAreReadOnly` checks that attachment requests only read-only session checks.

## Resource checks

| Checks | Where failures are caught |
| --- | --- |
| Configuration, selected build input and mount order | [Configuration tests](../cmd/jailcore/internal/configuration/) cover invalid inputs, symlink substitution, suppressed lanes and automatic file protection. `review_paths.py` checks frontend composition and public validation. `attachment.py` checks labels after relocation. |
| Publication and launch rules | [Launch rules](../cmd/jailcore/internal/pathpolicy/launch_test.go) check absent paths, warnings, launch metadata, permissions and refusal to overwrite. `TestSelectedAnchors` checks the exact publication rules with and without review. |
| SSH and proxy observations | [Session tests](../cmd/jailcore/internal/resources/session_test.go) check framing, refusal and transport failures. [Container tests](../cmd/jailbox-container/internal/readiness/) cover account, mount, marker cleanup, process, proxy and route checks. `validation_batches.py` runs the runtime decoy assertions with simulated SSH. |
| Wrapper setup and startup | [Wrapper tests](../cmd/jailbox-container/internal/wrapper/) cover account collisions and exhaustion, package failures, installation modes, keys and daemon launch. `container_start.py` runs the default command and its version check. Runtime exercises each positive image and rejects a conflicting account. |
| Personal client settings | The headless Debian and egress stages exercise curl and wget in fresh homes, then reuse and resume with symlinks and unusual settings through launch, shell and exec. The matrix checks exact preference bytes. |
| Permission inputs and relay setup | `host_permissions.py` replays the frontend request through `up` and stops at the first image probe. `host_review.py` prepares and stops a real relay session with simulated Podman and SSH. `TestScopeRequiresActiveSession` rejects a missing session. |

[Go resource tests](../cmd/jailcore/internal/resources/) supply independent
expectations for the arguments passed to Podman, SSH settings, staged
credentials and proxy files. They inject command errors, including failed
commands returning usable output. [Signal tests](../cmd/jailcore/internal/resources/signals_test.go)
run resource operations with a stand-in Podman in a private process group. They check
that Podman can finish after an interrupt, rollback ignores repeated signals
and warnings reach the caller directly. `home_setup.py` also sends HUP, INT and TERM during rollback after a provider failure and checks the original exit status and cleanup. Runtime inspects real detached launches.
The matrix records each persistent operation by name in a separate tagged
build. The shared state directory is created once. Its failure stops all
dependent file creation. Publication and cleanup have separate faults.

The tagged core records private clone creation, review remote registration and home setup at the Go calls that perform them. The matrix invokes Git, SSH and Podman directly. [Fault tests](../cmd/jailcore/internal/fault/operations_test.go) exercise failure timing. [Matrix harness tests](harness/parallel/lifecycle_matrix.py) omit required operations from synthetic traces and require rejection independently of worker logs. Only the eight real shards and their combined coverage job verify the complete run. Release validation rejects test tags and hook markers.

[Compatibility tests](../cmd/jailcore/internal/compatibility/) check recorded
mounts, network membership, published ports and labels. The attachment and
convergence suites run through the command boundary. They check failed
inspections, invalid receipts and mismatched proxy configuration, refusal before a session
or connection record, and preservation of existing resources on failure.
The SSH and Podman doubles exercise the
case of an external command returning output and failure together.

A local Linux sample ran the real Git fixtures twice with Go 1.27.4.
Checkout inspection in both modes took 0.85 and 0.80 seconds, host review
with changed programs took 0.74 and 0.75 seconds, and direct push after a
credential rewrite took 0.40 and 0.45 seconds. These times include fixture
setup and concurrent local load. They do not establish a speedup. Keep these
tests serial. The test process sets Git configuration, `RELAY_TEST_GLOBAL`
and `RELAY_TEST_DIR` for its child processes. Some cases also replace `PATH`.

## Coverage inventory

Portable suites are identified by globally unique basenames; find their files
under `tests/unit/` or recursively under `tests/harness/`.

This maps each contract to its tests. Each SSH defect proves its own refusal
and repaired baseline. Metadata and key-content representatives supply the
final relaunch proof for equivalent contracts.

| Contract | Current evidence |
|---|---|
| Machine defaults, environment grammar, compatibility digest and path validation | [Go configuration tests](../cmd/jailcore/internal/configuration/), `validate_command.py` and `schema_consumer.py` |
| Minimum Podman engine version | `podman_version.py` checks the first engine call, failed queries and exemptions across public commands. `TestCheckVersion` covers numeric boundaries and vendor suffixes. Runtime exercises real launch and filtered networking. |
| Host paths and tools | `TestPhysical` checks resolution and `project_boundary.py` checks refusal before Podman. `release_install.py` exercises installed commands with system tools on macOS and a restricted PATH on Linux. `bundle_install.py` checks that an incompatible sort leaves the installed release intact. |
| Project identity and SSH state layout | Go project naming tests, `project_state.py`, `lifecycle.py` and `machine_inventory.py` compare against independent fixture names and check failed helper output before Podman |
| Setup, retention defaults and reporting through both launch interfaces | `home_setup.py`, connection records and launch summaries, headless and editor workflows |
| Resource absence, fresh inventory, failed producers with plausible output, exact status framing | [Go inventory tests](../cmd/jailcore/internal/inventory/) cover every presence combination and failure before removal. `machine_inventory.py`, all matrix status observations |
| Running versus stopped versus unsupported container state; structure, hardening, mounts, and failed inspections | [Go lifecycle tests](../cmd/jailcore/internal/commands/), `convergence.py`, `validation_batches.py`, runtime security, constructed matrix and health variants |
| Ordinary/internal/external network suitability, attachment identity, recreated networks, unrelated members, subnet collision | Go network tests, `TestProxyAttachments`, `convergence.py`, corresponding matrix rows and runtime egress |
| Persistent/ephemeral/legacy/empty/corrupt/newline home metadata, ownership, data retention and recovery precedence | [Go lifecycle tests](../cmd/jailcore/internal/commands/), `lifecycle.py`, all home and combined-defect matrix rows; marker assertions before/after interrupted recovery |
| SSH metadata, key pairs, authorization, pin, receipt binding, staged/orphaned state and unsafe paths | `TestCredentialDamage`, `project_state.py`, Go credential tests and the live host-key mismatch check, all SSH defect matrix refusals/cleanup, explicit metadata/key-content relaunch representatives, interruption credential snapshots |
| A mount exposing a hidden file fails the probe. Passive probes skip shutdown grace and remove the container before its image and files. | `runtime_restart.py` with simulated Podman, real mount checks in runtime |
| Developer-owned Git settings | `lifecycle_git.py` isolates the host fixture. Runtime checks direct checkout lookup, relay commits with manual and scripted settings, matrix checks retained and replaced homes, and attachment rejects a bind mount at `/home/jailbox/.gitconfig`. |
| Runtime files, safe publication, cleanup ownership and failure propagation | `TestContainerArguments`, `test_cleanup.py`, existing fault-role requirements and interrupted cleanup assertions |
| Exact names, wildcards, malformed targets, HTTP and CONNECT ports, direct route denial and internal-only listener on launch and resume | `TestEgressEntries`, `TestProxyTargets`, `TestWildcardUpstream`, [runtime probes](lib/egress.py), [raw proxy requests](lib/sandbox/check-proxy-targets.sh) and `egress_tests.py` |
| Effective filter equivalence, configuration file safety and live SSH proxy delivery | Go network tests, `TestResumeReceipt`, `TestSessionEnvironment`, runtime egress, editor task inheritance |
| Images, mutable references versus immutable IDs, digest compatibility, protected build inputs | Go digest tests, `TestBuildSelectionChanged`, `convergence.py`, runtime mounts and lifecycle cleanup |
| Required connection validation, refusal framing and absence of mutation | All constructed and interrupted/recovered matrix connection observations; `connection_observer.py`, `attachment.py` |
| Exec and shell delegate to the same attachment boundary and refuse before execution | `exec.py`, `shell.py`; all constructed-state and targeted-failure matrix exec/shell observations |
| Exec binary stdin and shell PTY behavior | Constructed-state/targeted matrix observations; `running.up` transport and concurrent exec tests; headless argv/stdin/exit/terminal/signal coverage. Interruption sweeps use connection-info's full shared validation. |
| Healthy creation/reuse/resume; persistent and ephemeral stop/relaunch, reset/relaunch and clean/relaunch | Existing constructed-state matrix command cases and every interrupted recovery sequence |
| Interrupted launch/stop/reset/clean, failed rollback/removal, surviving dependencies, exact identities, unrelated resources, data and retryability | Full sweeps keep every discovered before/after/barrier case; focused sweeps (new ephemeral homes, ephemeral stop, persistent home reset with setup, every clean, resume, plain network, home setup) keep them at the steps that distinguish their recovery, and their other steps must run in order in a declared covering sweep (resume, plain network and home setup are declared exceptions); independent operation-role floors in `lib/lifecycle/contracts.py`, fixture snapshots/marker assertions and real recovery remain unchanged |
| Observer effectiveness and missing coverage | `lifecycle_observer.py`, `lifecycle_recovery.py`, `connection_observer.py`, `exec_observer.py`, `shell_observer.py`, `lifecycle_matrix.py`, `lifecycle_pool.py`; wrong-classification, suppressed-refusal, missing-operation and malformed-producer negative controls |
| Base image pins and release platforms | `go_build.py` checks image rendering, invalid pins and rebuilds. `convergence.py` checks that adjacent files cannot change the embedded proxy configuration. `version.py` rejects stale packaged images. `release_workflow.py` checks installer and matrix membership, and `bundle_install.py` checks download selection. |
| Public declarations, source/installed dispatch, nested layout, packaging and recursive installation | Go tests in `internal/configapi/` and `internal/cmd/apidiff/`, `release_notes_tests.py`, `lifecycle_pool.py`, portable dispatch/boundary/distribution suites, `bundle_install.py`, `version.py` (including validation before replacing release assets), `tests/portable/smoke.py` and runtime’s `build_checkout.py` |
| End-to-end Git relay through an installed jailbox | Relay gate, `tests/e2e/relay.py`; see [Git relay coverage](#git-relay-coverage) |
| The Git relay reconnects after an idle or active drop, keeps its container ID and policy, and never repeats a request | Matrix jobs `reconnect.hold`, `reconnect.direct`, `reconnect.lifecycle` |

## Running machine health

The matrix replays the [actual launch arguments](lib/health_variants.py)
with one fault at a time. Ten cases cover hardening, mount permissions,
unexpected overlays and masks. Two more interrupt SSH or the proxy.
Each damaged machine must still report running, refuse attachment, give
recovery advice and pass attachment after stop and relaunch with its home
marker intact. The upstream case must allow attachment.

The portable `attachment_health_fixtures` suite checks the changes and phase
records. The matrix writes `running.up/health-times` for all 13 cases.
See the [measurements](../plans/research/podman-comparison.md) for the phase
boundaries and why inspection alone cannot replace these live checks.

## CI timing records

CI keeps the following logs for seven days. Compare the same cases and
worker settings across runs. Nested timings overlap their enclosing cases.

- Each matrix worker writes `observation-times` with the case, phase, workload,
  start and end of successful observations, including any required snapshots.
  Fixture creation and repair are outside that interval. The home setup trace
  records the setup SSH command and its exit status in `events.live.setup-times`.
- Portable's `suites/unit/home_setup.py.log` records the launch that fails in
  the provider, the pause and release during rollback, and a separate retry
  with a retained completion marker. These are simulated launches. Exclude
  the deliberate pause when comparing elapsed times.
- Both relay shards write `system/commands.log`. Across the pair, match the
  seven `relay isolation` cases, individual setup commands and the
  `sandbox checkout snapshot` cases on each side of a refusal.

## Observation workloads

Constructed states, health variants and targeted failures retain full status,
connection-info, exec and shell observations. Discovered interruption cases use
status and connection-info before and after recovery. Their expected attachment
outcome remains independently determined from surviving fixture resources and
service evidence, not from connection-info's result. Their cleanup/relaunch,
markers, identities, and dependencies are still checked at every point.

Observation artifacts identify the workload used. Unknown workloads fail
explicitly. The portable observer test verifies both workload selection and
that a failed required readiness check cannot publish a successful observation.
Case counts describe refusal/repair cases.
`recovery-coverage` records which representative supplies a shared relaunch proof.
Every grouped defect must independently establish absence of containers,
networks, and credentials, preserved home contents and labels, and retained
unrelated runtime content. The representative must be selected and have the
same complete row contract; missing or non-equivalent representatives fail.
The 50-case sample contains no grouped SSH rows. Its running and stopped rows
exercise directory and file-only writable policies, and running.up includes
writable-permission and undeclared-overlay health variants.
The 150-case sample includes 14 standalone SSH cleanup cases absent from full runs.
Compare only shared work and measure fault groups separately.

## Measurement and acceptance

Compare runs of the same sample with identical path-policy, recovery and
observation workloads. Hold worker count, host limits, and image preparation
fixed. When workloads differ, compare only the work they share or measure a
fresh baseline. Measure bounded fault jobs separately. Use a warm-up and
repeated runs to report the spread and work avoided.

Acceptance requires portable coverage on Linux and on macOS for releases,
permission-sensitive checks under both `0022` and `0002`, the runtime, matrix
and relay gates, and both real editor clients. Run results, environment limitations, timing evidence,
and local log locations belong in the handoff.

Writable-path coverage runs in these matrix rows: running exercises a
directory lane with alternating read-only/writable descendants and repeated
entries, stopped resumes a file-only lane, and
mismatched-digest changes writable policy before explicit recovery. The retained
home launch fault fixture uses a writable exception inside a read-only child
of a directory lane; its SSH launch probe is a
required fault boundary. Snapshot selection stays bounded at 46 comparisons. Selected
snapshots include the small project fixture to catch attachment mutations.
The alternating mount fixture runs `check-writable-paths.sh`
against overlays selected by the real planner on every positive image. It
requires in-place writes to a single file, denies sibling creation and file
replacement, and checks read-only files and directories inside a writable
directory. A commit must succeed while Git config and hooks resist writes.
Separate writable file and directory decoys must each fail validation with
their identity, modes, modification times and contents intact. SSH reads
the live root mount flags using the same command as a writable-root control.

The [shutdown comparison](../plans/research/test-efficiency.md) recorded
wrapper stage times of 27s on Alpine, 39s on Debian, 51s on Fedora and 41s
on Node in run 51277245921 (`1bbbf08`). The respective ranges in runs
51252239878 (`1a5ea35`), 51253950050 (`977dbe4`) and 51256944138 (`c8e6a91`)
were 75–83s, 102–112s, 99–113s and 99–117s. All 20 shutdown waits disappeared.
One later run, different processors and a changed Fedora image limit that
comparison. These measurements predate the Go container migration.

Portable `review_paths`, `validation_batches`, `attachment`, and `schema_consumer`
checks cover rejection and read-only observation; runtime wrapper checks prove
kernel enforcement, regular-file writes and protected Git commits. Effective
path-policy coverage adds repeated alternation, automatic file protection inside
an exception, silent overlap suppression and user-managed symlink destinations.

Hidden-path coverage gives the running/stopped rows native file and
ancestor masks. Three health variants remove masks or add unauthorized overlays
at/below masked destinations, including a foreign source at an exact file mask.
Fresh-home and retained-home launch interruption fixtures include masks, so
native creation failure and subsequent cleanup run in the fault sweep.
Portable hidden-path and attachment checks
cover policy/refusal and batched inspection; runtime fixtures build selected
Containerfiles before masking and assert hidden contents, denied deletion and
replacement, writable siblings, readable aliases, and unchanged host contents.
These native-mask fixtures use the relay-off policy. The relay gate uses ignored
host-only names, tests initial clone separation and ordinary filesystem access
with both relay modes, and checks publication refusals.

The runtime gate compares noninteractive SSH startup with `exec`, checks
binary input and exit status, and breaks the session proxy settings to
verify that attachment refuses. Wrapper tests inject a conflicting key tool,
shell startup file and loader setting before server startup.

## Git relay coverage

Go relay tests exercise initial copies and rollback, restart from interrupted
fills, branch renames, incomplete history and damaged objects. They measure
the first and repeated check uploads against a 129 MiB sending pack with
and without a remote. These use the relay directly with disposable local
Git repositories. The commands package also checks rollback of filled copies.

`lib/relay_checks.py` covers post-setup Git warnings, configured hook
collisions, fresh launch, reuse, resume and login profile recovery.
The Go relay configuration tests distinguish local ownership conflicts
from effective destinations selected by rewrites and includes.

The Linux relay gate uses public jailbox commands, an isolated checkout installation, and disposable SSH and
HTTPS Git servers with test credentials. Its cases cover:

- Fetch, pull and push over both transports; missing and restored credentials,
  server rejection, conditional HTTPS configuration and sandbox-only hooks.
- Credential isolation from the sandbox, diagnostics and logs, and relayed
  transfers despite an unrelated egress allowlist.
- Rebase and force-with-lease, stale leases, tag and deletion permissions,
  direct default-branch rewrites and hold-to-direct publication. Go relay tests
  race a default-branch rewrite against a newer tip, exercise server rejection
  and push without an advertised default branch.
- Host review of live and stopped branches, pruning, read-only review remotes,
  linked worktrees, remote-name collisions and missing review helpers.
- Clone separation, trusted launch inputs, advisory file permissions, writable lanes
  and Git metadata, and hidden-path revalidation.
- Publication and review policy in direct and hold modes, including
  exact host-reviewed commits and refusal to publish them to another remote;
  ordinary Git operations and restored file permissions.
- The check remote in hold and direct mode, including empty fetches,
  check-only pushes, Fedora pre-commit refusals and recovery guidance when
  a check cannot run. Relay-off projects have neither the remote nor the
  hook. Host review excludes refused branches and accepts review-required
  branches.
- Large-transfer integrity, terminal cancellation and relay-client
  disconnection, with independent host-process termination checks.
- Remote synchronization, reuse, resume, stop/relaunch, clone work and review approvals retained across reset,
  clean/fresh clone and uninstall review-remote removal or preservation.

Cases check server refs, host repository state and sandbox results, including
unchanged state after refusals. Runtime verifies direct network denial, proxy
enforcement and image Git over SSH without a relay socket or wrappers.
Editor tasks also verify image Git resolution. Go transport tests reject
unsupported requests. Matrix interrupts relay state publication and service
startup on a fresh launch, then retirement, draining and replacement on
resume. It also covers idle and
active tunnel drops, unknown outcomes and explicit retries, attachment refusals
while disconnected, bounded retry during outages, and service retirement when
the original container stops or is replaced. Editor covers relay behavior within
both editors, and portable retains the detailed Go transport and policy tests.

Real Git providers, macOS desktop credential helpers and visual editor
verification remain outside this gate. The manual record below covers a GitHub repository. The first complete CI run,
on 2026-12-04, took 26.5 minutes: 25 seconds of image preparation and 25.5
minutes of cases. CI now splits the cases into two jobs. Their 45-minute timeout
allows for slower runners.

## Manual Git relay verification

On 2026-11-30, manual Git relay verification was performed on a Debian 13
x86_64 host with Podman 5.4.2, Git 2.47.3, VSCodium 1.143.17232, and the
`node:22-bookworm` development image (sandbox Git 2.39.5). The installed
jailbox reported `dev`; the exact build commit was not recorded.

Using a private GitHub repository, the check covered clone isolation, read-only
mounts, SSH and HTTPS fetch/push, hold and direct modes, host review and pull,
branch pruning, remote synchronization, editor publication and automatic
fetching, resume after an external container stop, clone persistence, and
cleanup and uninstall. This was a focused manual smoke check.
Visual VS Code verification, macOS desktop credential helpers, and an upstream
provider rejection in the editor were not exercised manually in that session.
