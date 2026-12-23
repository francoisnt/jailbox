# 10.9.6 test cost investigation

Approved findings, 2026-12-23. 10.9.7 will remove the shutdown wait for passive mount probe containers, give editors two seconds to close and propagate shutdown failures. Keep every assertion. Pushes and pull requests now skip macOS portable; releases keep it. In the sampled runs, relay and macOS portable usually determined when CI finished. The matrix spends the most runner time. Faster cleanup would free runners earlier, with no expected change to the finish time of these workflows.

## 10.9.7 verification

The working tree based on `50eb5ca` removes the grace period only for the five sleeping mount probes per positive image. The editor keeps two seconds for a clean exit and ten seconds to verify forced shutdown. The test changes leave the gate, worker and matrix schedules unchanged.

Local harness checks passed under both `0022` and `0002`. A simulated container inspection exposed the hidden Containerfile and the probe rejected it. The harness checked removal by name, container before image before files, and failures removing the container or image. A simulated editor clock checked both deadlines. Failed bootstrap and final closes failed the conditional stage even when exit cleanup succeeded. These checks use doubles and establish no real shutdown times.

Post-push evidence is pending. Compare several ordinary Linux runs with A–C below. Record run IDs and revisions, tools, worker counts, resource limits and cache conditions. Compare matching phases, jobs and shards, total runner time for matching jobs, longest dependency chain and queue delays separately. Report variation, failures and any gaps before attributing savings.

- Check all five results in each of four positive wrapper logs and count matching shutdown timeouts once per log. Expect zero across 20 probes.
- Match both clients by stage and record request-to-fallback intervals and graceful, forced or failed exits. Check bootstrap, cache reuse, proof installation and activation, fresh attachment, tasks, reopen, resume, switch and Git relay across runs.

## CI baseline

Normal first-attempt pushes to dev. A, B and C refer to the December 23 runs below. The four revisions have identical `src`, `tests`, `scripts`, `Containerfile` and workflow trees. B's macOS job was cancelled. Use its completed Linux jobs only. The older run has no available artifacts.

| Run and commit | Sum of successful jobs | Eight matrix jobs | Longest chain of job durations | Elapsed to final check | Delay from Go selection finishing to macOS starting |
|---|---:|---:|---:|---:|---:|
| [Dec 15](https://github.com/francoisnt/jailbox/actions/runs/49437829818) `23b3462` | 116m56s | 55m03s | 13m14s | 13m25s | 4s |
| [A](https://github.com/francoisnt/jailbox/actions/runs/51252239878) `1a5ea35` | 117m36s | 60m57s | 11m33s | 15m16s | 304s |
| [B](https://github.com/francoisnt/jailbox/actions/runs/51253950050) `977dbe4` | 112m18s partial | 61m03s | incomplete | 15m30s | cancelled |
| [C](https://github.com/francoisnt/jailbox/actions/runs/51256944138) `c8e6a91` | 124m59s | 64m10s | 11m48s | 11m57s | 3s |

Job totals include host preparation and uploads. The longest chain adds Go selection, relay and the final check, excluding scheduling gaps. Elapsed spans run creation through the final check. Start delays include scheduling overhead. In A the Mac finished last. In the other two successful runs relay finished just 3s and 1s after macOS. Matrix coverage took 8–10s after the shards. Inner workers overlap and their seconds must not be added to runner totals.

Gate steps in seconds, ranked by typical duration. Matrix shows the slowest shard. These baseline totals include the general host forwarding work 11.0 removes. No recommendation targets that work.

| Gate | Dec 15 | A | B | C |
|---|---:|---:|---:|---:|
| Relay | 756 | 628 | 873 | 667 |
| Portable macOS | 729 | 569 | — | 663 |
| Matrix | 414 | 464 | 536 | 582 |
| Runtime | 445 | 484 | 475 | 469 |
| Portable Linux current Bash | 327 | 356 | 400 | 474 |
| Portable Linux Bash 4.4 | 333 | 326 | 231 | 231 |
| VSCodium | 298 | 290 | 325 | 289 |
| VS Code | 274 | 258 | 283 | 300 |
| Lint | 138 | 94 | 119 | 105 |

Source data are GitHub job and step timestamps plus the corresponding gate logs, stage phases and matrix worker logs. Runtime artifact IDs in A/B/C order are 17628374397, 17629754086 and 17631516078. Relay IDs are 17629880722, 17630862225 and 17632215025. Linux used ubuntu-24.04, portable also used macos-latest. Portable used four Linux workers and three Mac workers in A. Matrix used two per shard and runtime two per pool. Sandbox Git was 2.47.3 on Debian and 2.56.1 on Fedora in all three relay logs. Exact runner loads, resource limits, cache hits and full tool versions were not established. Treat ranges as observations. No before/after speedup has been measured.

## Ranked findings and coverage

### 1. Remove only the wait in runtime

In `tests/integration/runtime-security.sh`, `assert_writable_lanes` runs one alternating-policy probe and four file/directory mask combinations on each of four positive images. Each uses `sleep 300` to hold mounts open while the test runs the real checker and its independent mutations. After the checks, forced removal waits ten seconds and then kills sleep. Each run recorded exactly five such warnings in each positive wrapper stage log. Across three runs that is 60 timeouts. Count stage logs once, excluding their copies in the gate log.

| Runtime phase, seconds | A | B | C |
|---|---:|---:|---:|
| Build programs | 16 | 22 | 21 |
| Install from checkout | 49 | 43 | 43 |
| Wrapper pool including builds | 229 | 205 | 202 |
| Headless pool | 190 | 205 | 203 |

Across the 12 positive stage logs the interval from the last image probe to the hand-built lane result was 3–13s. From there through the five planned cases it was 53–67s, including 50s of waits. Those intervals include fixture work. Reassess duplication after eliminating the waits.

The 200 seconds of waits per run fall on two workers, each running two positive stages. Holding other costs fixed gives about 100 seconds off the wrapper pool, well above the 27s observed spread. Verify actual savings on subsequent ordinary runs. Use zero grace for removal of these specific passive containers, including their failure trap, retaining checked removal and cleanup order. The relay server fixture already uses `podman rm -f --time 0`. Do not change shutdown of SSH, proxies, application containers or fault fixtures.

Require all five probes per image to finish and the matching timeout warnings to disappear. Exercise failure after launch and verify exact container, image and temporary directory cleanup with the original failure retained. Confirm a wrong overlay or exposed mask still fails. Compare matching stage durations, runner totals, scheduling and last finish separately, keeping all gates, shards and coverage proof.

### 2. Shorten the wait for editor shutdown

I rechecked the editor finding from the independent report against individual stage logs. Every close request reached forced shutdown, then reported exit. VS Code recorded 14 per job, taking 155/154/156 combined seconds from request to fallback. VSCodium recorded 18 per job, taking 198/200/198s. Across 96 closes each interval was 11–12s, including the close command and ten-second grace period. This does not establish why the request failed or how much time a faster exit would save across two workers.

Try two seconds of grace instead of ten in `cleanup_editor_workspace` before the existing profile-specific fallback. Keep the graceful path and the full post-kill exit check. Only the harness demonstrates graceful exit in this sample. Confirm both clients still bootstrap, populate the cache, install the proof extension, reopen with a fresh connection, switch and complete relay tasks reliably over repeated runs. Check that unrelated editor processes survive. Compare the same stage counts, request-to-fallback intervals and whole jobs. If a state write is required, verify it explicitly.

In `tests/e2e/editor-smoke.sh`, `run_editor_stage` calls `run_stage` with `|| result=1`, which suppresses Bash's stop-on-error behavior throughout that call. A failed bootstrap close therefore lets `install_proof_extension` run. At final shutdown I reproduced a second failure with stubs. The conditional caller saw success when `cleanup_editor_workspace` returned 27 and subsequent workspace cleanup succeeded. Test both paths under conditional invocation and verify the exit trap preserves failure.

### 3. Most relay time is inside public exec calls

| Logged work, seconds | A | B | C |
|---|---:|---:|---:|
| Installed system suite | 582 | 805 | 616 |
| 562 public exec calls | 377 | 516 | 387 |
| 40 up attempts including refusals | 99 | 141 | 113 |
| 118 checkout snapshots within exec | 73 | 103 | 75 |
| 55 isolation commands within exec | 45 | 60 | 48 |
| 314 Podman exec calls | 31 | 36 | 32 |

Command totals sum reported tenths of seconds. They overlap the enclosing cases and include work inside the sandbox, such as Git transfers and hooks. The logs do not isolate entry overhead. All 31 successful up calls per run together took 94/133/107s, mixing creation, resume and reuse. In C, the retained clone workflow took 165s, both-mode check remote and commit hooks 137s, and authentication and isolation 108s. The fixture also builds and starts isolated SSH and HTTPS servers, creates repositories, checks refs independently, toggles rejection, removes resources and verifies absence. Server commands have a different job from sandbox commands. Their costs cannot predict the savings from bypassing public attachment.

Keep the before and after snapshots in `tests/lib/relay_retained.py`. They check refs, index, worktree bytes, ignored files and remotes even on refusals. Reading only server refs misses local corruption. Keep all seven isolation checkpoints. Each transport checks after success, missing credentials and server rejection following credential restoration. The seventh checks conditional configuration. A conservative experiment in `relay_additional.py` could group path checks and pair process and mount observations, leaving environment and Git configuration separate. That would avoid 27 entries. Keep path arguments out of the process listing, check each producer and scan both streams for credentials before logging. Inject failures and leaks into each observation. The 55 calls are the total cost at stake, and the replacement still has work to do. Defer until 11.2.3 changes exec and attachment, then remeasure the same checkpoints.

The independent report proposes combining refusal and both snapshots. I counted 36 failed commands between snapshots per run. The surrounding snapshots cost 45.2/64.3/46.6s, including the Git and filesystem work that must still run. A single session loses a fresh post-refusal attachment and could leak the snapshot's `GIT_OPTIONAL_LOCKS=0` into the attempted command. Keep separate calls now. In 11.2.3 measure batching independent setup steps first, retaining individual failure status, diagnostic attribution, credential auditing and short-circuiting. Adjacent commands alone do not demonstrate safe grouping.

Host-only credential refusal and restoration establish that the disposable servers enforce authentication. Without that control, a permissive server could hide a broken relay. Keep SSH and HTTPS, real server rejection, clone isolation, hidden names, hooks, history and lease rules, approval bound to the reviewed commit and destination, hold/direct/off differences, remote collisions, review and uninstall, large transfer integrity, cancellation and disconnect. Go policy tests cannot establish which refs reached a real server or which host processes survived.

### 4. Matrix spends more on constructing and repairing states than on a single observation

Shard gate seconds in shard order were 445/434/414/367/464/376/429/402 in A, 361/420/532/354/400/536/396/320 in B and 343/442/472/409/449/519/582/291 in C. The slowest shard changes, but 11 jobs lack scheduling weights. Four relay launch jobs took 206–393s each against a 60s default. I replayed the eight-shard assignment and two-worker queues. The existing weights reproduced actual membership. For each run I used the other two runs’ rounded mean job durations as new weights. Simulated longest worker time changed from 414 to 412s, 493 to 433s and 538 to 443s. This holds individual costs constant and omits worker overhead. The gains are uneven, total work is unchanged and 11.0 removes two unweighted jobs. Refresh the timing file directly after 11.0 using the surviving workload. This needs no scheduler rewrite.

| Matched case seconds summed across workers | A | B | C |
|---|---:|---:|---:|
| Historical 50-case selection | 819 | 737 | 746 |
| 136 shared cases from the 150 selection | 1494 | 1430 | 1468 |
| running.up within both samples | 257 | 214 | 205 |
| 311 interruption cases excluding host forwarding | 3459 | 3582 | 3810 |
| 76 up.false interruptions within those cases | 746 | 755 | 899 |
| 72 Git relay up interruptions | 966 | 1059 | 1128 |
| 21 stop.false interruptions | 229 | 253 | 256 |

These are selections from full runs. The historical 150 selector includes standalone stop and clean for seven SSH defects for which the full matrix runs only launch refusal and repair under `lifecycle_row_case_applies`. Those 14 timings are unavailable. Reset is outside both historical selections. Neither subtotal measures standalone sample elapsed time.

For the 21 persistent-home stop faults, split each worker's case interval at the first and last timestamped output of the injected stop and of its recovery commands. Setup through first stop output took 84/98/94s, stop output spanned 10/9/11s, intervening survivor checks and observation took 32/34/35s, recovery through relaunch output took 70/82/79s and final checks took 33/30/37s. Boundaries include silent work and one-second rounding. Observation alone cannot be isolated. Each fault checks inventory and connection before and after repair. The 50 cases recorded 125 full observations including exec and shell. The interruption sweep already avoids repeating those transports.

Keep all interruption points, independent mutation traces, rollback and removal failures, home and credential markers, surviving identities and dependencies, cleanup retries, unrelated resources and relay reconnection under drops, stalls, stop and replacement. A mock cannot show whether a killed process left a usable machine. Keep status separate from readiness. The expensive running.up case includes 13 health variants and 27 full observations. Ten variants replay altered creation arguments for hardening, writable/read-only mounts, sockets, overlays and masks. The remaining three exercise SSH, proxy or upstream behavior. Compare static settings with real create/inspect in 11.2.2.1, with init only if needed. Keep real running attachment refusal, recovery and allowed upstream behavior. Moving an argument check alone cannot replace these outcomes.

### 5. Portable and local checks

On macOS in A and C, native Go tests took 204/259s, including 185/234s for the core Git relay package. Among the largest parallel suites were attachment (101/121s), lifecycle pool (90/90s) and bundle install (79/102s). On Linux with current Bash the minimum-Git check took 114/125/142s. It builds Git 2.34.0 and exercises the real relay and frontend review against that version. Ordinary Git and the separate Bash 4.4 job do not establish minimum-version compatibility.

I ran two edit and retest cycles in a disposable clone of `c8e6a91` on Linux amd64, Go 1.27.4, Git 2.47.3, two CPUs of quota, 10 GiB limit and two suite workers. Each edit renamed a Go parameter and its uses in the review command, followed by a run without edits. All four `tests/run dev` runs passed. Seconds are rounded by the runner. Native vet includes formatting. The Git relay package runs within Go tests.

| Run | Total | Program builds | Windows build | Native vet | Cross vet | Go tests | Git relay | 92-suite pool |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| edit | 218 | 4 | 8 | 1 | 18 | 73 | 71.6 | 114 |
| unchanged | 193 | 4 | 0 | 0 | 0 | 74 | 71.7 | 114 |
| edit | 193 | 4 | 0 | 1 | 1 | 73 | 71.9 | 114 |
| unchanged | 251 | 3 | 0 | 1 | 0 | 77 | 75.1 | 169 |

The first complete run warmed cross vet and the Windows build. Earlier attempts had already populated the build cache. I excluded one run where the oversized upload exhausted the 512 MiB temporary filesystem and one where a trial edit changed a tested diagnostic. The four complete runs used a larger temporary filesystem. The warm edit tied one unchanged run. The second unchanged run took 58s longer, 55s of that in the suite pool. The largest pool costs were bundle installation (36–58s), version checks (30–60s) and home setup (24–30s). Their work can overlap. The cause of the final slowdown is unknown. These samples cannot establish an edit penalty or savings. An edit affecting shared packages or shell code could cost more.

Running Go tests alongside portable suites could shorten the macOS job. The proposed 120–190s gain assumes spare capacity and similar suite durations under contention. No CI trial was run. Pushes and pull requests now skip that job because hosted runners are often unavailable: two of seven sampled runs waited about five minutes and B's job never received a runner. Releases still run it.

Keep fresh Go tests. In an isolated copy, `TestWorktreeProjectIDMatchesLaunch` passed, then passed from cache. After replacing its Bash project hash helper with one returning a wrong value, the cached run still passed. The same test with `-count=1` caught the wrong ID. Go cannot reliably track inputs opened by subprocesses here. The relay fixtures also set process-wide environment variables, precluding indiscriminate parallel execution.

### 6. Remaining runtime and editor work

The following groups map to [core resource verification](../../tests/core-verification.md) and [frontend verification](../../tests/frontend-verification.md). Unit and harness tests simulate Podman, including failure, cleanup and packaging cases. Inventory probes, fault wrappers, resource ledgers, editor cache seeding, image preparation and CI prerequisite checks support the scenarios below. Treat their cost as part of those workflows. Keep exact ownership, bounded workers, cancellation, cleanup after partial creation and diagnostic logs. Never share a mutable project, home, server state or credentials across independent cases to save setup.

| Scenario | What the current test can catch and what must remain |
|---|---|
| Checkout installation | Real Podman with host Go made unusable catches incorrect build inputs, missing target helpers, version and install layout problems. Reinstall disables both build tools to catch lost fingerprint reuse. The portable installer double also covers failed rebuilds leaving a working install. |
| Wrapper builds and image probes | Debian, Alpine and Fedora exercise distinct package managers. Debian tests restrictive installed inputs and builds the ordinary cache for reuse. The Node stage exercises a custom entrypoint, an occupied UID, retention of existing accounts, mapped writes and usable Node. A pre-existing managed user must fail for the expected reason. Keep actual launch, mapping, installed helpers and SSH on each applicable image. The production probe's network and capability restrictions apply before startup. |
| Hand-built writable lanes | `check-writable-paths.sh` bypasses the planner. It alone combines in-place file writes, refusal of sibling creation and replacement, nested file and directory denials, a real Git commit and denied Git config and hook writes. Keep until a planned fixture reproduces all outcomes and fails when individual protections are broken. |
| Planned overlays and masks | `check-path-policy.sh` exercises alternating exceptions, automatic protection and symlink destinations. `check-hidden-paths.sh` crosses exact file and ancestor masks with both parent policies, including aliases, replacement, sibling access and unchanged host data. Keep actual builds from subsequently hidden inputs, inventory and kernel checks. The production validator must flag deliberately writable file and directory decoys in separate checks and preserve file bytes, metadata and link type. A correct planned mount cannot show the validator detects a broken one. |
| Wrapper SSH and hardening | Retain invalid runtime directory, exposed key refusal without repair, pinned restart preserving bytes, mapped identity, private authentication files, immutable rules, absent sockets, capability and forwarding checks. Hand-set flags only exercise that fixture. Production argument inspection and matrix damage cases must still catch missing jailbox flags. |
| Headless lifecycle | Keep isolated single-resource status checks using create without startup where possible. Keep real init, launch, SSH port agreement, shell startup, PTY, signals, argv and stdin, host ownership, config anchors, home setup, reuse, external stop/resume, changed build inputs after stop, relaunch, UID remapping and home/image cleanup. In A/B/C Debian fixture setup took 6/6/6s, first launch 25/25/24s, stop 1/1/1s and frontend relaunch 27/29/29s. These launches exercise different build inputs. |
| Filtered network | Keep actual proxy environment, downloader settings, allowed access, direct route, DNS, disallowed host and port denial, network identity, digest refusal and subnet collision. A working editor cannot prove bypasses fail. Missing `getent` can look like blocked DNS. A failed curl can also mean a lookup or connection failure. Preserve the positive request and require evidence of the intended refusal when revisiting these tests. |
| Editor | Keep both pinned clients, supported image sets, bootstrap and cache fallback, isolated profile, remote task proof, reopen, resume, switch refusal and recovery, and Git relay inside the editor. The alternate client stub checks selection only. VS Code skips Alpine. Editor preparation uses positive images only. System suites took 224/240s for VS Code and 240/267s for VSCodium in A/B. |
| Matrix resources | Construct actual missing, mixed, disconnected and mismatched resources, colliding subnets, damaged credentials, broken home labels and combined defects. Keep distinct refusal, precedence, preservation and retry outcomes. Simulate failed producers and pure decisions separately. Do not infer safe recovery from an inventory response. |

### Dependency checks and limits of the evidence

The wrapper's wrong-pin check changes a test-written known-hosts file under a test-written SSH configuration. Refusal by itself demonstrates OpenSSH behavior. Keep the restart and server identity proof. Move the negative check to a jailbox-generated client configuration and distinguish a host-key mismatch from an unreachable server. Portable `ssh-config` and `ssh-generation` test generated settings and damaged files. The matrix exercises real damaged-state recovery. Neither alone proves a live mismatched server is rejected.

The wrapper's failed `touch /etc/.integration-test` can pass on an ordinary permission error or SSH failure. A successful command reading the live root mount's flags, with a writable-root negative control, would distinguish those cases. Keep production `ReadonlyRootfs` validation and the matrix's changed-root refusal. The fixture's own home-directory bind and literal socket paths also cannot establish which mounts production passed. Avoid counting those as independent production configuration evidence.

The host credential controls, Git merge shape, Git version prerequisite and account collision setup establish that a regression would be observable. Keep those controls. No expensive dependency-only scenario has demonstrated safe deletion. An independent review challenged the hand-built mounts, isolation batching and security claims. It identified the weak root write check and the need to separate path arguments from process inspection. No coverage removal is proposed.

## Deferred work and ownership

| Plan | Work to evaluate and evidence to retain |
|---|---|
| 11.0 follow-up | Refresh `tests/lib/lifecycle/timings` from normal post-removal runs. Compare held-out shard timings, verify unchanged job membership across the eight shards and require the independent coverage check. |
| 11.2.2 | Move attachment and convergence decisions to in-process resource doubles, preserving failed inspections, incompatible resources, credential checks and refusal before session creation. Compare portable suite and Go package totals. Use generated SSH settings for live pin rejection. Profile relay fixture setup and process-wide environment dependencies before attempting parallel Go tests. |
| 11.2.2.1 | Compare real production arguments via create/inspect with full readiness including setup and teardown. Test deliberately wrong flags, mounts and masks. Measure again after 11.0 and identity removal. Keep kernel effects and real attachment. |
| 11.2.3 | Reprofile the seven relay isolation checks and snapshots after the exec port. Measure repeated lifecycle observations separately from fixture creation and repair. Preserve independent inventory, attachment and survivor evidence. Time home setup, including provider failure, rollback and retained markers, as launch tests move to Go. |
| 11.2.5 | Verify migrated fault hooks, role counts, missing-operation failures, full interruption coverage and removal of redundant shell interception. Compare matching case sets and all eight shards. |
| 11.3 | Reassess per-image repetitions and hand-built mounts when changing wrapper setup and validation. Preserve Git and regular-file failures, check effective root flags and exercise wrong mounts. Compare post-timeout stage costs. |
| 11.5.1.1 | Profile the dev runner with repeated warm edits and unchanged runs. Keep external-input regressions fresh and check cancellation and failure propagation before changing scheduling. |
| 11.5.1.2 | Compare matching bounded samples and fault groups during the lifecycle runner migration. Report the historical sample mismatch separately and keep independent coverage proof. |
| 11.5.1.3 | Recheck setup reuse during external test migration, including shell profile restoration and editor cache ownership. Compare matching headless and editor phases. Preserve real client and relay outcomes. Distinguish network denials from tool and transport failures in the egress fixture. |
| 11.5.1.4 | Measure repeated packaging builds while migrating packaging. Keep separate release stamps, version mismatch refusals, failed rebuild preservation, installation from source and reinstall without tools. |
| 11.5.1.6 | Separate Git 2.34 build time from its test time before evaluating reuse. Preserve verified inputs, fresh CI tests and Linux Bash 4.4 coverage. |

Podman is unavailable locally. Existing logs suffice to identify the shutdown wait. Measuring any replacement or claiming savings requires subsequent runs with matching work, tools, worker budgets and cache conditions.
