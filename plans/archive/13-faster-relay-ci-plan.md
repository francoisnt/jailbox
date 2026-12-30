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

**Result.** Podman now uses the development image, copied program and environment, user ID and jailbox version to decide when to reinstall packages. Removing the source fingerprint lets a checkout and an installed copy share that step. No departures. Balancing the jobs awaits two CI measurements of this change.

**Review.** No findings or objections. A regression test checks that the wrapper build passes only the three required build arguments.

**Convergence.** Codex gpt-6.3-astra and Claude claude-opus-5-6 accepted the cache change in one review round without disagreement.

**Decisions.** The user published the existing local commit before the run. No design decisions, provisional choices or changes awaiting host review.

**Checks and limits.** All 77 suites in `tests/run dev wrapper-cache bundle-install container-start relay-fixtures` passed with `TMPDIR=/var/tmp` after the smaller `/tmp` filled up. Podman was unavailable locally. All six CI gates and the relay logs must confirm the result.
