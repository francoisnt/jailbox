# Frontend verification evidence

The frontend uses the public CLI as a consumer. This map lists
what the tests cover. Gate runs and handoffs record results.

## Portable contracts

Portable suites are identified by globally unique basenames; find their files
alongside Go code in `cmd/jailbox/`, under `tests/unit/` or recursively under `tests/harness/`.

| Contract | Regression evidence |
|---|---|
| Strict file grammar, controls/NUL, anchors, deduplication, inherited-policy removal, unrelated environment preservation, value-free notices | `policy_test.go`, value-free names/order in [Go lifecycle tests](../cmd/jailcore/internal/commands/); public launch/headless/file-validation NUL refusals in `frontend_cli.py` |
| Real public file validation without engine/SSH/editor prerequisites; file-only keys and selected-file failures | `frontend_cli.py`, `validate_command.py`; failed child validation in `frontend_editor.py` |
| Identical up/connection-info environments, command order, current validation after successful up, failure status and prevention of editor launch | `launch_test.go`, `frontend_editor.py` with `fixtures/editor-client/core.py` |
| Both editors' exact bootstrap sets reach the launch summary, digest gate and rendered filter. Wildcards survive file parsing. Equivalent machine, frontend and headless launches reuse the sandbox. Policy changes fail without mutation. | `frontend_cli.py` with the existing convergence engine/transport fixture; Go network tests and [Go digest tests](../cmd/jailcore/internal/configuration/) retain core set semantics |
| Default/selected anchors reach digest and read-only mount arguments; external selection adds no anchor; prelisted anchors allow equivalent selection | `frontend_cli.py`; actual mount immutability remains in runtime `e2e/headless.py` |
| File-only editor selection, automatic Codium/Code fallback, ignored inherited editor variables, complete preflight refusals, inventory failures, versions differing from pins | `frontend_editor.py` |
| Editor C library warning | `editor_test.go` covers glibc and Alpine musl thresholds. `frontend_editor.py` checks launch after unknown or failed probes. Runtime checks supported images over SSH and redirects only the editor probe to Ubuntu 18.04 for real glibc 2.27 before the recording editor starts. |
| Required connection values/order, NUL framing, duplicates, truncation, malformed input, opaque trailing fields | `editor_test.go`; launch refusal after malformed records in `frontend_editor.py` |
| Independent JSON round trips for spaces, quotes, backslashes and Unicode; personal proxy preservation; no terminal proxy block | `editor_test.go`, `lib/editor/proof.py`, `frontend_editor.py` |
| Safe settings preparation/publication/cleanup; concurrent edits; prior data preserved; no editor after publication failure | `editor_test.go`, `frontend_editor.py`; fixtures cover both umasks |
| Profile relocation and empty/unset fallback; invalid paths refuse before core calls | `frontend_editor.py` |
| Terminal Ctrl-C during setup finishes rollback, direct signals keep their exit status | `frontend_editor.py` with a pseudo-terminal and the simulated core's signal handlers |
| Stop retains grants. Confirmed reset and cleanup revoke mount, setup, Git program and direct push approvals | `host_permissions.py` |
| Failed first settings write retries with defaults. Existing profiles preserve deletions | `frontend_editor.py`, `editor_test.go` |
| Init suggestions, stable ordering, one live assignment, applying multiple suggestions, no-overwrite and safe publication | `policy_test.go`; no runtime prerequisites in `init_config.py`; running/stopped/network/home inventories preserved in `frontend_cli.py` |
| Declaration-driven dispatch and config-selection restrictions; machine commands have no editor/file dependency | `cli_dispatch.py`, `internal/configapi/api_test.go`, `validate_command.py`, `exec.py`, `shell.py` |
| Private core imports, state paths and engine access forbidden across the boundary | Go's `internal` package rule, `boundary_test.go` |
| Runtime layout, installer paths, release packaging, generated references, discovery-based lint/syntax | Existing portable gate, `release.py`, `TestInstallTree`, `container_start.py`, `embedded_programs.py`, `lint_discovery.py`, `portable/smoke.py` |
| Test editor shutdown allows two seconds before forced termination and ten more to verify exit. A failed close blocks proof installation or fails final cleanup. | `editor_session.py` |
| Reopen/resume requires fresh task proof; frontend failure prevents readiness/task checks; switch launches do not seed using stale machine policy | `editor_smoke_setup.py`, `editor_session.py` |
| Human SSH instructions quote the identity-derived path even under symlinked temporary roots | `ssh_instructions.py`; fixture uses physical paths like the CLI |

## Real runtime and lifecycle evidence

`e2e/headless.py` retains core assertions for SSH, mounts, proxy enforcement,
resource reuse and cleanup. The headless test checks server delivery of all eight proxy variables;
`TestResumeReceipt` checks refusal of missing or inconsistent container
proxy input, and the Go wrapper tests check startup validation and failure
propagation. The real editor task remains the proof that
these variables reach editor-launched tools.

The headless launch and the filtered Codium fixture both use `--config config/runtime.conf`. The terminal checks call `jailbox shell` and `jailbox exec` with the same file and no machine settings. Only the independent `jailcore connection-info` check receives the matching environment. The headless case exercises login, resize and signals. The Codium case checks login, literal arguments and binary input.
Changed policy refuses exec and shell, leaves container inspection unchanged,
and cannot execute the marker command.

The lifecycle matrix owns the full resource-state and interruption
matrix, attachment refusals and mutation observations. Frontend commands are
not added to its lifecycle membership. Core identity and authorized-key checks
remain in the wrapper/security/attachment tests; they are not editor assertions.

Compare fixture setup and cleanup for the same image and network mode in the headless and editor phase logs. Time attachment separately. Headless launches with `--no-editor` and restores the original login profile after terminal checks. Editor launch includes bootstrap and must produce fresh remote task results even when the server archive is cached.

## Real editor evidence

`e2e/editor_smoke.py` and `lib/editor/workflows.py` use the selected pinned editor
on its supported image stages. The fixture writes file `EDITOR`.
The gate observes actual remote extension-host attachment, editor task execution,
workspace writes, effective settings through the editor configuration API, and
proxy inheritance inside `editor-validate.sh`. Proof is checked after the editor
task completes; no direct SSH probe can supply the proof. Tasks run on folder
open and through the proof extension's acknowledged task API.

The filtered stage occupies the first subnet candidate and checks the fallback proxy address through `jailcore connection-info`. Both editors must reach the allowed HTTPS endpoint from the remote extension with `http.proxy` unset. Fresh profiles have the same four settings in both network modes. Reopen and resume preserve a saved comment and require fresh task results.

Filtered headless, editor and config-selection switches refuse when policy
changes. After explicit stop/relaunch with all bootstrap hosts and anchors
prelisted, those switches succeed, finishing with a fresh real-editor task.
CI installs one pinned editor per job: the alternate editor is a recording
client for the selection/composition switch, while the selected real editor
proves attachment before and after it. Both pinned clients are exercised by
their respective jobs.

## Public CLI coverage

The frontend is the consumer under test. Public version and schema commands are
verified directly. An external orchestrator owns its version-range policy.

| Boundary | Tests |
|---|---|
| Version framing, invalid stamps, source and installed version identity | `version.py`, `portable/smoke.py` |
| Schema framing, new declarations, invalid declarations and dependency isolation | `machine_inventory.py`, `internal/configapi/api_test.go` |
| File-to-environment composition, identical up/connection-info inputs, command order and failed producers with plausible stdout | `policy_test.go`, `frontend_editor.py`, `frontend_cli.py` |
| Required connection framing and semantics, missing/duplicate/truncated records, opaque future values | `editor_test.go`; `frontend_editor.py` proves a future field preserves launch arguments/settings and duplicate or invalid required values prevent launch and settings publication |
| Real public CLI composition, filtered exec/shell attachment and changed-policy refusal | `e2e/headless.py`, `lib/attachment.py` |
| Real editor attachment, settings, reopen and policy switching | `e2e/editor_smoke.py` |

## Release verification

Release acceptance requires all six complete gates against the final tree,
including the separate VS Code and VSCodium editor jobs. Runtime, matrix and
relay require Linux and Podman; editor also needs its selected editor and a display
or Xvfb. Portable simulations cannot establish these results. Run outcomes,
revision identity, environment limitations, and local evidence locations belong
in the handoff, not this coverage inventory.
