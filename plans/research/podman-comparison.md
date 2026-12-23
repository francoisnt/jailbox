# Podman configuration checks after the Go resource migration

## Decision

Keep all 13 live health cases. Inspection detected every deliberate configuration fault, but only a running machine showed that jailbox still reported it as running, refused attachment without changing it, gave recovery advice and preserved the home through repair. The Go resource tests already check argument construction and failed creation. We removed the temporary runtime comparison after measuring it. Repeating it would test Podman's reporting without replacing a jailbox check.

Keep the matrix phase timings for 11.2.3. After the lifecycle port, compare the same variants and verify refusal, recovery and successful attachment again. A single pair of runs on different processors cannot establish savings or normal run-to-run variation.

## Normal CI runs

Both dev pushes passed all six gates and full matrix coverage on attempt 1 on 2026-12-23. A is [51416700404](https://github.com/francoisnt/jailbox/actions/runs/51416700404) at `3bb0ee2`. B is [51433551394](https://github.com/francoisnt/jailbox/actions/runs/51433551394) at `b5dd128`. Times below are seconds in A / B order.

| Measure | A | B |
|---|---:|---:|
| All successful jobs, summed runner time | 6,323 | 6,599 |
| Eight matrix shard jobs, summed runner time | 3,488 | 3,577 |
| Lifecycle work summed across workers | 5,583 | 5,854 |
| Runtime wrapper and headless stages summed across workers | 469 | 622 |
| Longest dependent chain of jobs | 529 | 533 |
| Start delays on that chain | 12 | 12 |
| Run creation through final check | 541 | 545 |

Worker intervals overlap inside jobs. The longest chain ran through Go selection (5 / 5), shard 7 in A and shard 2 in B (511 / 514), matrix coverage (9 / 12) and the final check (4 / 2). Each start added three seconds including scheduling overhead. Current-Bash portable finished at 530 seconds in A, after shard 7 at 522 but before coverage finished. Shard 4 determined neither run's finish time.

### Matrix

All 78 jobs and 497 cases matched by name and shard. Job time includes host setup and uploads. Lifecycle elapsed includes fixture setup and cleanup. Worker time sums the lifecycle `timings` records across two workers per shard. Processor names abbreviate AMD EPYC and Intel Xeon models.

| Shard | Jobs / cases | Processor A / B | Job | Lifecycle elapsed | Worker sum | Artifact A / B |
|---|---|---|---:|---:|---:|---|
| 1 | 10 / 64 | 9V45 / 9V45 | 423 / 439 | 358 / 378 | 704 / 744 | 17697284382 / 17706075925 |
| 2 | 10 / 50 | 8573C / 7763 | 506 / 514 | 385 / 438 | 760 / 861 | 17699626021 / 17706425718 |
| 3 | 9 / 75 | 6975P-C / 8573C | 413 / 495 | 328 / 423 | 636 / 831 | 17699780505 / 17705457069 |
| 4 | 10 / 55 | 8370C / 9V74 | 457 / 465 | 384 / 385 | 749 / 751 | 17699850477 / 17703464956 |
| 5 | 10 / 64 | 6975P-C / 9V45 | 342 / 375 | 261 / 314 | 508 / 609 | 17699416030 / 17704059783 |
| 6 | 10 / 53 | 7763 / 7763 | 462 / 473 | 386 / 390 | 759 / 763 | 17698229311 / 17705234448 |
| 7 | 10 / 64 | 9V74 / 9V74 | 511 / 484 | 436 / 413 | 860 / 811 | 17698252725 / 17703899281 |
| 8 | 9 / 72 | 9V45 / 6975P-C | 374 / 332 | 310 / 247 | 607 / 484 | 17699800233 / 17706196029 |

Even the three processor matches varied from 49 fewer to 40 more worker-seconds. On shard 4, `row.running` took 286 / 288 and `running.up` took 259 / 261. A lacks phase records. The [earlier study](test-efficiency.md) measured 257, 214 and 205 seconds before the Go resource migration, a different workload.

### Runtime

Artifacts 17697234757 / 17703899235 recorded AMD 7763 / 9V74. The job took 365 / 463 and its gate step took 332 / 422. Program builds took 21 / 17, checkout builds 42 / 56, wrapper tests 109 / 163 and headless tests 160 / 186. Each pool used two workers.

| Stage | Wrapper A / B | Headless A / B |
|---|---:|---:|
| Debian | 52 / 63 | 92 / 116 |
| Alpine | 31 / 44 | 49 / 51 |
| Fedora | 63 / 105 | 53 / 70 |
| UID owned by another user | 49 / 93 | — |
| User conflict | 14 / 13 | — |
| Egress | — | 66 / 67 |

Debian headless phases were fixture 6 / 5, initial launch 23 / 26, attachment 15 / 13, network 0 / 0, convergence 6 / 5, stop 1 / 2, frontend relaunch 28 / 34, home lifecycle 13 / 23 and cleanup 0 / 1. The extra comparison took 7 seconds in B. The other phases alone totaled 92 / 109.

Runtime and matrix recorded Ubuntu 24.04.5, four CPUs and Podman 4.9.3. Image digest prefixes matched for Debian 13 (`44d3090379a2`, also used in matrix), Alpine 3.25 (`4982316723c1`) and Fedora 45 (`278bbb8021a5`). The comparison wrapper build after cleanup logged 14 cache hits after the base step. Overall cache state, concurrent load, effective CPU and memory limits and complete toolchain equivalence are unknown.

## Configuration and lifecycle measurements in B

The Debian stage launched one healthy machine through readiness and reused its production arguments for unstarted copies. It replaced the name and container ID file, omitted detached mode and shared the prepared image, project, network and home. Setup took under 0.001 seconds, launch 2.533 and running inspection 0.046. The healthy copy took 0.057 to create, 0.035 to inspect and 0.055 to remove. Final absence verification took 0.034, reuse with unchanged live identity 1.344 and stop 0.708. The surrounding stage includes overhead and records final project cleanup separately.

Each altered copy showed exactly the intended defect. Independent expectations checked root writes, capabilities, privilege escalation, both mount modes, unexpected mount destinations and the recorded mask option. Podman needed no initialization to report these. The mask option shows intent only. Real sessions still verify hidden contents. The probe name was recorded before creation and each copy removed by ID. Portable simulations covered failed creation, inspection, mismatched names, failed assertions and removal errors. Real CI exercised successful cleanup.

The first three timing columns come from the Debian stage log, counted once. The remaining columns come from adjacent timestamps within each variant in shard 4's `running.up/health-times`. All times are seconds, rounded independently. The runtime copies used one combined policy. Matrix launched independent fixtures, including a protected file where runtime used a protected directory.

| Variant | Create | Inspect | Remove | Setup | Damage | Observe | Recover | Verify |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| rootfs | .163 | .042 | .057 | 3.301 | .435 | 2.865 | 3.503 | 3.560 |
| capabilities | .054 | .042 | .045 | 4.069 | .485 | 3.144 | 3.758 | 3.620 |
| privileges | .051 | .042 | .048 | 3.462 | .507 | 2.754 | 3.558 | 3.545 |
| protected-mount | .048 | .040 | .043 | 3.279 | .805 | 2.795 | 3.146 | 3.408 |
| socket-mount | .106 | .040 | .077 | 3.489 | .448 | 2.843 | 3.097 | 3.524 |
| writable-mount | .056 | .046 | .044 | 3.380 | .446 | 2.788 | 3.194 | 3.499 |
| undeclared-overlay | .054 | .222 | .048 | 3.522 | .487 | 2.882 | 3.246 | 3.514 |
| missing-mask | .050 | .039 | .065 | 3.423 | .534 | 2.769 | 3.265 | 3.533 |
| mask-overlay | .064 | .058 | .086 | 3.359 | .434 | 2.828 | 3.226 | 3.431 |
| mask-socket | .155 | .041 | .047 | 3.407 | .487 | 2.811 | 3.127 | 3.623 |
| Ten configuration faults | .801 | .613 | .559 | 34.691 | 5.067 | 28.479 | 33.121 | 35.256 |
| SSH | — | — | — | 3.110 | .052 | 11.903 | 13.357 | 3.388 |
| Proxy | — | — | — | 4.059 | .045 | 33.876 | 14.055 | 4.876 |
| Allowed upstream | — | — | — | 4.331 | .000 | 4.561 | — | — |

Setup resets the previous fixture, launches and seeds the home. Damage includes removal and replay or service interruption. Observation includes snapshots, inventory, connection information, exec and shell. Recovery includes stop, relaunch and the retained home marker. Verification repeats the observations. The upstream case permits attachment and needs no repair. Final worker cleanup falls outside these intervals.

The ten altered copies took 1.973 seconds combined (0.131–0.323 each). The ten live cases took 136.614 seconds (13.279–15.076 each), and all 13 variants took 234.228 of the 261 seconds in `running.up`. Those totals cover different work. The copies never asked jailbox to attach or recover, so their timings cannot establish a saving.
