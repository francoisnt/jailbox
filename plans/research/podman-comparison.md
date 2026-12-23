# Podman configuration checks after the Go resource migration

## Decision

Keep the live checks. The [earlier study](test-efficiency.md) measured 257, 214 and 205 seconds for the whole running.up case. That 52-second range predates the Go resource implementation and includes setup and recovery. It cannot establish the cost of any individual check today. No saving or equivalent replacement has been demonstrated.

The Go resource tests already check the exact launch arguments and simulate failed creation. Runtime can show how Podman interprets those arguments. The matrix also asks whether jailbox reports a damaged machine as running, refuses attachment without changing it, gives recovery advice and preserves the home through stop and relaunch. Removing a launch would lose that evidence even if inspection were free.

## Go resource baseline

[Run 51416700404](https://github.com/francoisnt/jailbox/actions/runs/51416700404), attempt 1 on dev at `3bb0ee2`, passed all six gates and the full matrix coverage check. Jobs consumed 6,323 runner-seconds, including 3,488 across the eight matrix shards. The overlapping work inside those shards totaled 5,583 worker-seconds. The runtime job took 365 seconds, including 92 seconds summed across Debian headless phases. Shard 4 took 457 seconds, including 259 for `running.up`. The baseline has no per-variant breakdown.

The run took 541 seconds. The longest chain used 5 seconds for Go selection, 511 for shard 7, 9 for matrix coverage and 4 for the final check, plus 12 seconds of start delays. Shard 7 finished at 522 seconds and current-Bash portable at 530. Speeding up shard 4 alone would have left the finish time unchanged.

The runner used Ubuntu 24.04.5, four CPUs and Podman 4.9.3. This single sample gives no estimate of variation. Runner load, matching resource limits and equivalent build caches remain unconfirmed. Check wrapper cache hits after cleanup before comparing launch times.

Runtime artifact 17697234757 and matrix artifacts in shard order 17697284382, 17699626021, 17699780505, 17699850477, 17699416030, 17698229311, 17698252725 and 17699800233 supply the stage and worker records.

## Matched comparisons

The Debian headless stage records `podman-comparison|case|phase|seconds` in its stage log. Use the stage log once, excluding copies in the gate log. The healthy control measures setup, production launch through readiness, running inspection, creation without startup, inspection, removal, cleanup verification, reuse and stop. Each damaged copy measures creation, inspection and removal. Include the surrounding stage phase for overhead and the cost of generating the original arguments. The control shares the prepared image, project, network and home with the copies. Only the live machine runs processes. Each copy has a separate name and receipt from the live machine. The stage records the probe name before creation and removes each successful creation by ID even on inspection failure.

| Deliberate change | Independent observation on the copy |
|---|---|
| Writable root, partial capability drop, omitted privilege restriction | Root filesystem flag, bounding or effective capabilities, security options |
| Writable protected mount, read-only writable lane | Mount destination and write flag |
| Extra engine socket path or writable mount below protection | Unexpected destination in the mount list |
| Missing masks | Recorded security option for both paths, which proves only requested masks |
| Overlay inside the hidden directory or over the hidden file | Unexpected destination even when a live mask might obscure it |

The comparison uses one combined policy and changes one setting per copy. Matrix keeps its original independent fixtures, including a protected file where the combined policy uses a protected directory. Compare healthy creation and launch on the same fixture. Do not subtract the time of a static copy from a full matrix case as a projected saving. None of these settings requires a running process to inspect its configuration. Initialization would still leave effective restrictions, SSH and proxy behavior untested.

For each matrix worker’s `running.up/health-times`, subtract adjacent timestamps within the same variant. The columns are variant, phase starting and time in seconds. Bash 4.4 rounds to whole seconds. Setup includes resetting the previous fixture, launch and home seeding. Damage includes argument replay or service interruption. Observation includes snapshots, inventory and all three attachment paths. Recovery includes stop, launch and the home marker. Verification repeats the observations after repair. The allowed upstream case ends after observation. Match the same variant before and after the lifecycle port in 11.2.3.

## Evidence to record from normal CI

Record run IDs, revisions, attempts, artifact IDs, runner and tool versions, image inputs, workers, limits and cache conditions. Compare matching runtime stages and matrix jobs and shards, including the whole running.up interval where older logs lack phase records. Report repeats and ranges, total worker time, slowest dependent job chain and queue delays separately. Keep the full matrix coverage result with each run.

The comparison is temporary. When recording the results, remove the Debian runtime phase, `tests/lib/podman_comparison.py`, `tests/lib/check-podman-comparison.py` and the harness call. Keep `health_variants.py` and the matrix timings for 11.2.3. Adopt a cheaper check only if it catches the same failures and the net saving exceeds observed variation.
