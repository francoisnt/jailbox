# 15. Clearer Go structures

## Intent

Start after plan 14.2 and complete this plan before v0.6.0. Make core's Go code easier to read and harder to misuse. Behavior does not change. [R1](#r1-types)

### Required outcomes

1. Related values are grouped in named types instead of long lists of strings.
2. The private value the frontend passes to core has a documented name and one declaration used by both programs.

### Acceptance

All six gates pass without weakening existing test expectations. Commands, output, resource names, saved state and compatibility checks stay the same, so an existing sandbox still opens after the update.

### Non-goals

Do not rewrite every structure or change package boundaries. Plan 17.2 removes the remaining v0.5.2 support.

## Implementation detail

Start with `machine` and `launch` in core's `commands` package, then review other structures with many string fields. Replace `_JAILBOX_LAUNCH_CHECK` with the shared declaration. Change only code that becomes easier to read.

### Design rationale

#### R1. Types

Fields such as `dev, proxy, network, home, generation` are all plain strings, so the compiler cannot catch two being swapped. Grouping them documents what belongs together. Doing this before the release puts it under the same final VM assessment as the other changes. The cost is more core code to review before users see a benefit.

## Implementation report

**Result.** Core's `machine`, `sandbox` and `launch` now group Podman names, host paths, network route, observed state, launch permissions, home setup and rollback records in named types. Compatibility checks, resource settings, forwarding and Git review code reuse such groups where several strings always travel together. Both programs share one documented declaration of the private launch value and its checksum inputs in `internal/hostinputs/launch.go`. The launch checksum has its own type, so the compiler rejects mixing it with the configuration digest or relay scope. `ARCHITECTURE.md` describes the exchange. There are no departures from the plan and no behavior changes.

**Kept as they were.** `LaunchSettings`, `LaunchManifest`, `upstream`, `Home`, `Wrapper`, `Build`, `Credentials` and the smaller compatibility checks already name their fields clearly or define a saved format.

**Review.** The reviewer raised no findings.

**Convergence.** Codex `gpt-6.3-astra` implemented and Claude `claude-opus-5-6` reviewed. Both accepted after one round, without a disagreement. The reviewer considered the new `ObservationScope` justified: the home name moved into the shared group of names, so the lighter check after startup needs an explicit choice.

**Decisions.** No user decisions, provisional choices or changes waiting for host review.

**Checks and limits.** `tests/run dev` with all 77 unit and harness suites passed under umask `0022`, and all Go tests passed under `0002`. The reviewer ran four suites against core built before and after the change: all 6,015 calls to the simulated Podman and SSH matched after masking temporary values, and old and new frontends and cores worked in every pairing. The public API output is identical. Existing test expectations are unchanged. Real Podman, relay and editor behavior was not tested locally and depends on CI.
