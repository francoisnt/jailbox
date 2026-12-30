# 13. Faster relay CI

## Intent

Complete this plan before plan 14, so that every later plan waits less for CI. Stop the relay tests from reinstalling the same system packages, then share the remaining work evenly between their two CI jobs. The slowest relay job currently decides how long a full CI run takes.

### Required outcomes

1. **Unchanged images are reused.** Building the jailbox image no longer depends on a separate fingerprint of the source folder. A checkout and an installed copy with the same container program, development image, user ID and version share the cached installation step. [R1](#r1-separate-fingerprint)
2. **The two relay jobs take similar time.** Move independent cases between them using case times recorded after the first outcome. Every case still runs exactly once. [R2](#r2-balancing-order)

### Constraints

- Changing the container program, the development image or its declared environment, the user ID or the jailbox version still repeats the installation step.
- Host uninstall stays in the same job as the two cases whose projects it needs.
- Coverage, the number of CI jobs and the behavior of installed copies do not change.

### Acceptance

All six gates pass after each outcome. After the first, the relay logs show no repeated package installation for unchanged inputs. Take the case times for the second from at least two normal CI runs. Compare the relay jobs and the slowest CI path before and after, following the CI timing rules in `AGENTS.md`, and report run IDs, revisions and variation. Report a smaller gain than expected as it is.

### Non-goals

Do not move package installation into an earlier image layer, add CI jobs or remove relay cases. [R3](#r3-package-layer)

## Implementation detail

Commit the two outcomes separately, because the second needs CI times from the first.

- **Fingerprint:** remove `cacheKey` and the parameter that carries it from `src/host/core/internal/resources/images.go`, and `JAILBOX_INSTALL_CACHE_BUST` with its `:` command from `src/container/Containerfile.wrapper`. Remove `TestWrapperCache` and adapt `TestWrapperStageBuild` and `TestWrapperPrograms`.
- **Balance:** change the job numbers in `CASES` in `tests/e2e/relay.py`, and the lists written out separately in `tests/harness/parallel/relay-fixtures.py`.

### Design rationale

#### R1. Separate fingerprint

Podman already tracks the files copied into the image and the build values its commands use. The extra fingerprint also covers `tinyproxy/Containerfile`, which this image does not use and the installer removes. Checkout and installed copies therefore get different fingerprints and keep replacing each other's cached step. In CI run 51968401344, the relay jobs reinstalled packages 14 times, nine of them in the slower job. Removing the fingerprint should save that job about 165 seconds. Correcting its file list was rejected because it would keep code that repeats Podman's work.

#### R2. Balancing order

Reinstallations distort the current case times, so balancing first would give the wrong split. The expected further gain is 50 to 60 seconds. Together, both outcomes should shorten the slowest CI path from about 13.5 to 10 minutes. These are estimates from one run.

#### R3. Package layer

A separate package layer would reinstall less often, but upgrading jailbox would then stop bringing in newer OpenSSH packages.

## Implementation report

**Result.** Podman tracks the development image, copied program and environment, user ID and jailbox version. Removing the source fingerprint lets checkout and installed builds share setup. Four independent cases changed jobs. Each of the 13 cases runs once, with host uninstall after its two projects. No departures.

**Review.** Claude flagged sorting one case separately and maintaining a third list for local runs. Codex initially thought the exact local order was required. After clarifying that only dependencies require an order, Codex grouped cases by job and removed both additions.

**Convergence.** Codex gpt-6.3-astra and Claude claude-opus-5-6 agreed after four review rounds, one for the cache and three for the split.

**Decisions.** The user published the existing local commit and reran CI. No user design decisions, provisional choices or changes awaiting host review.

**Checks.** The dev checks passed 77 suites with `TMPDIR=/var/tmp` after the smaller `/tmp` filled up. Added suites included wrapper-cache, bundle-install, container-start and relay-fixtures for setup, then relay-fixtures for the split. Podman was unavailable locally.

**Measurements.** Seconds from Linux CI. Worker time sums jobs. Path time sums the longest chain of dependent jobs. Queue shows the range of individual job waits.

| Run | Revision | Relay jobs | Worker time | Path | Queue |
| --- | --- | --- | --- | --- | --- |
| 52527428007 | 64d8c54 | 816 / 479 | 6959 | 864 | 3–4 |
| 52644314870 | 99946f2 | 823 / 638 | 6834 | 832 | 2–4 |
| 52646512296 | ff81550 | 661 / 585 | 6827 | 746 | 2–3 |
| 52647582300 attempt 1 | 3d11238 | 481 / 466 | 6318 | 607 | 3–34 |
| 52647582300 attempt 3 | 3d11238 | 641 / 384 | 6037 | 655 | 3–4 |

All three baselines repeated installation 14 times in 39 builds. Both full attempts reused all 39. Attempt 1 had an unrelated VS Code server download failure. Attempt 2 reran the failed editor job and passed. Attempt 3 passed all six gates.

The split uses case times from attempts 1 and 3. Reassigning those times reduces the projected gaps from 23 and 227 seconds to under 1 and 11 seconds. Both used Podman 4.9.3 and two wrapper workers. Runner speed varied widely, and other jobs can determine the full CI time. The new split still needs CI verification.
