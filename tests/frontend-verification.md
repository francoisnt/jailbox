# Frontend verification evidence

The frontend uses the public CLI as a consumer. This map identifies existing
coverage and the integration cases added during its closing verification;
it does not introduce a separate frontend gate. A listed test is coverage, not
a claim that a platform or complete gate has passed. Run results belong in the handoff.

## Portable contracts

Portable suites are identified by globally unique basenames; find their files
alongside Go code in `src/host/frontend/cmd/jailbox/`, under `tests/unit/` or recursively under `tests/harness/`.

| Contract | Regression evidence |
|---|---|
| Strict file grammar, controls/NUL, anchors, deduplication, inherited-policy removal, unrelated environment preservation, value-free notices | `policy_test.go`, value-free names/order in [Go lifecycle tests](../src/host/core/internal/commands/); public launch/headless/file-validation NUL refusals in `frontend-cli.py` |
| Real public file validation without engine/SSH/editor prerequisites; file-only keys and selected-file failures | `frontend-cli.py`, `validate-command.py`; failed child validation in `frontend-editor.py` |
| Identical up/connection-info environments, command order, current validation after successful up, failure status and prevention of editor launch | `launch_test.go`, `frontend-editor.py` with `fixtures/editor-client/core.py` |
| Both editors' exact bootstrap sets reach the digest gate and rendered filter; machine/frontend/headless equivalent reuse; actual policy changes refuse without mutation | `frontend-cli.py` with the existing convergence engine/transport fixture; Go network tests and [Go digest tests](../src/host/core/internal/configuration/) retain core set semantics |
| Default/selected anchors reach digest and read-only mount arguments; external selection adds no anchor; prelisted anchors allow equivalent selection | `frontend-cli.py`; actual mount immutability remains in runtime `e2e/headless.py` |
| File-only editor selection, automatic Codium/Code fallback, ignored inherited editor variables, complete preflight refusals, inventory failures, versions differing from pins | `frontend-editor.py` |
| Required connection values/order, NUL framing, duplicates, truncation, malformed input, opaque trailing fields | `editor_test.go`; launch refusal after malformed records in `frontend-editor.py` |
| Independent JSON round trips for spaces, quotes, backslashes and Unicode; personal proxy preservation; no terminal proxy block | `editor_test.go`, `lib/editor/check-settings.py`, `frontend-editor.py` |
| Safe settings preparation/publication/cleanup; concurrent edits; prior data preserved; no editor after publication failure | `editor_test.go`, `frontend-editor.py`; fixtures cover both umasks |
| Profile relocation and empty/unset fallback; invalid paths refuse before core calls | `frontend-editor.py` |
| Terminal Ctrl-C during setup finishes rollback, direct signals keep their exit status | `frontend-editor.py` with a pseudo-terminal and the core launch traps |
| Stop retains grants. Confirmed reset and cleanup revoke mount, setup, Git program and direct push approvals | `host-permissions.py` |
| Failed first settings write retries with defaults. Existing profiles preserve deletions | `frontend-editor.py`, `editor_test.go` |
| Init suggestions, stable ordering, one live assignment, applying multiple suggestions, no-overwrite and safe publication | `policy_test.go`; no runtime prerequisites in `init-config.py`; running/stopped/network/home inventories preserved in `frontend-cli.py` |
| Declaration-driven dispatch and config-selection restrictions; machine commands have no editor/file dependency | `cli-dispatch.py`, `src/internal/configapi/api_test.go`, `validate-command.py`, `exec.py`, `shell.py` |
| Private functions/globals/state paths and engine access forbidden across the boundary | `frontend-boundary.py`, `scripts/check-frontend-boundary.py` |
| Migrated runtime layout, installer paths, release packaging, generated references, discovery-based lint/syntax | Existing portable gate, `release.py`, `TestInstallTree`, `container-start.py`, `embedded-programs.py`, `lint-discovery.py`, `portable/smoke.py` |
| Test editor shutdown allows two seconds before forced termination and ten more to verify exit. A failed close blocks proof installation or fails final cleanup. | `editor-session.py` |
| Reopen/resume requires fresh task proof; frontend failure prevents readiness/task checks; switch launches do not seed using stale machine policy | `editor-smoke-setup.py`, `editor-session.py` |
| Human SSH instructions quote the identity-derived path even under symlinked temporary roots | `ssh-instructions.py`; fixture uses physical paths like the CLI |

## Real runtime and lifecycle evidence

`e2e/headless.py` retains core assertions for SSH, mounts, proxy enforcement,
resource reuse and cleanup. The generated SSH configuration uses no client
`SetEnv`. The headless test checks server delivery of all eight proxy variables;
`TestResumeReceipt` checks refusal of missing or inconsistent container
proxy input, and the Go wrapper tests check startup validation and failure
propagation. The real editor task remains the proof that
these variables reach editor-launched tools.

The headless launch and the filtered Codium fixture both use `--config config/runtime.conf`. The terminal checks call `jailbox shell` and `jailbox exec` with the same file and no machine settings. Only the independent `jailcore connection-info` check receives the matching environment. The headless case exercises login, resize and signals. The Codium case checks login, literal arguments and binary input.
Changed policy refuses exec and shell, leaves container inspection unchanged,
and cannot execute the marker command.

The lifecycle matrix continues to own the full resource-state and interruption
matrix, attachment refusals and mutation observations. Frontend commands are
not added to its lifecycle membership. Core identity and authorized-key checks
remain in the wrapper/security/attachment tests; they are not editor assertions.

Compare fixture setup and cleanup for the same image and network mode in the headless and editor phase logs. Time attachment separately. Headless launches with `--no-editor` and restores the original login profile after terminal checks. Editor launch includes bootstrap and must produce fresh remote task results even when the server archive is cached.

## Real editor evidence

`e2e/editor-smoke.py` and `lib/editor/workflows.py` use the selected pinned editor
on its existing supported image stages. The fixture writes file `EDITOR`.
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
their respective jobs; this is not a claim that both GUI binaries ran in one job.

## Closing consumer coverage audit

The existing frontend is the consumer under test. Public version and schema
commands are verified directly; an external orchestrator's version-range policy
is not implemented by jailbox and needs no duplicate consumer fixture here.

| Boundary | Existing evidence and focused integration coverage |
|---|---|
| Version framing, invalid stamps, source and installed version identity | `version.py`, `portable/smoke.py` |
| Schema framing, new declarations, invalid declarations and dependency isolation | `machine-inventory.py`, `src/internal/configapi/api_test.go` |
| File-to-environment composition, identical up/connection-info inputs, command order and failed producers with plausible stdout | `policy_test.go`, `frontend-editor.py`, `frontend-cli.py` |
| Required connection framing and semantics, missing/duplicate/truncated records, opaque future values | `editor_test.go`; `frontend-editor.py` proves a future field preserves launch arguments/settings and duplicate or invalid required values prevent launch and settings publication |
| Real public CLI composition, filtered exec/shell attachment and changed-policy refusal | `e2e/headless.py`, `lib/attachment.py` |
| Real editor attachment, settings, reopen and policy switching | `e2e/editor-smoke.py` |

## Release verification

Release acceptance requires all six complete gates against the final tree,
including the separate VS Code and VSCodium editor jobs. Runtime, matrix and
relay require Linux and Podman; editor also needs its selected editor and a display
or Xvfb. Portable simulations cannot establish these results. Run outcomes,
revision identity, environment limitations, and local evidence locations belong
in the handoff, not this coverage inventory.
