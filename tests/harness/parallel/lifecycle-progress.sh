#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
# shellcheck source=tests/lib/lifecycle-jobs.sh
source "$ROOT/tests/lib/lifecycle-jobs.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
pass() { printf 'PASS %s\n' "$*"; }
fail() { printf 'FAIL %s\n' "$*" >&2; exit 1; }
mkdir -p "$tmp/worker-1" "$tmp/worker-2"
# A small manifest exercises the progress display independently of matrix size.
printf '%s\n' absent.up absent.stop trace.up.false trace.stop.false failed-new-container-cleanup > "$tmp/expected-fixed"
: > "$tmp/worker-1/cases"
: > "$tmp/worker-2/cases"
: > "$tmp/worker-1/expected-faults"
: > "$tmp/worker-2/expected-faults"
[[ $(lifecycle_case_label "$tmp" absent.up) = 'CASE [matrix 1/2] absent.up' ]] || fail 'matrix numbering'
[[ $(lifecycle_case_label "$tmp" trace.up.false) = 'CASE [discovery 1/2] trace.up.false' ]] || fail 'discovery numbering'
[[ $(lifecycle_case_label "$tmp" failed-new-container-cleanup) = 'CASE [targeted failures 1/1] failed-new-container-cleanup' ]] || fail 'targeted numbering'
lifecycle_progress "$tmp" | grep -Fq '0/5 known completed' || fail 'initial provisional total'
printf '%s\n' 'interrupt.up.false.1.before' 'interrupt.up.false.1.barrier' > "$tmp/worker-2/expected-faults"
[[ $(lifecycle_case_label "$tmp" interrupt.up.false.1.barrier) = 'CASE [interruptions up/false 2/2] interrupt.up.false.1.barrier' ]] || fail 'trace-local numbering'
printf '%s\n' 'absent.up|2' 'interrupt.up.false.1.before|3' > "$tmp/worker-2/cases"
lifecycle_progress "$tmp" | grep -Fq '2/7 known completed | matrix 1/2 | discovery 0/2 | interruptions 1/2 known (discovering) | targeted 0/1' || fail 'cross-worker progress'
awk '/^trace\./ {print $0 "|1"}' "$tmp/expected-fixed" > "$tmp/worker-1/cases"
lifecycle_progress "$tmp" | grep -Fq '4/7 completed | matrix 1/2 | discovery 2/2 | interruptions 1/2 | targeted 0/1' || fail 'final discovered total'
if lifecycle_case_label "$tmp" nonexistent >/dev/null; then fail 'unknown case accepted'; fi
pass 'numbered case types and dynamic completion totals across workers'

# Exercise the real gate dispatcher with stand-ins for expensive suites.
# Scheduling is tested separately; keep this dispatch trace deterministic.
export JAILBOX_TEST_JOB_LIMIT=1
# Do not let the surrounding CI job change the simulated local dispatch.
# Individual scenarios explicitly enable CI behavior below.
export GITHUB_ACTIONS=false
mkdir -p "$tmp/tree/tests/lib" "$tmp/tree/tests/integration" "$tmp/tree/tests/e2e" "$tmp/bin"
cp "$ROOT/tests/run" "$tmp/tree/tests/run"
cp "$ROOT/tests/lib/logging.sh" "$tmp/tree/tests/lib/"
cp "$ROOT/tests/lib/gates.sh" "$tmp/tree/tests/lib/"
cp "$ROOT/tests/lib/portable-pool.sh" "$ROOT/tests/lib/run-suite.py" "$tmp/tree/tests/lib/"
mkdir -p "$tmp/tree/scripts/lib"
cp "$ROOT/scripts/lib/"{process-pool,worker-resources}.sh "$tmp/tree/scripts/lib/"
mkdir -p "$tmp/tree/src"
cat > "$tmp/tree/scripts/build-programs.sh" <<'BUILD'
#!/bin/bash
if [[ $1 = --matrix-core && $2 = */jailbox-core ]]; then set -- --matrix-core; fi
if [[ $1 = --wrapper-tests && $2 = */wrapper.test ]]; then set -- --wrapper-tests; fi
printf 'scripts/build-programs|%s\n' "$*" >> "$SUITE_TRACE"
exit "${FIXTURE_BUILD_STATUS:-0}"
BUILD
cat > "$tmp/bin/go" <<'GO'
#!/bin/bash
if [[ "$1" = vet ]]; then
    printf 'go|%s|%s\n' "$GOOS" "$*" >> "$SUITE_TRACE"
    exit "${FIXTURE_CROSS_VET_STATUS:-0}"
fi
printf 'go|%s\n' "$*" >> "$SUITE_TRACE"
if [[ "${GOOS:-}" = windows && "$1" = build ]]; then
    exit "${FIXTURE_WINDOWS_BUILD_STATUS:-0}"
fi
GO
chmod 755 "$tmp/bin/go"
printf '#!/bin/bash\nexit 0\n' > "$tmp/bin/podman"
chmod +x "$tmp/bin/podman"
cp "$tmp/bin/podman" "$tmp/bin/setsid"
for tool in ssh ssh-agent ssh-add ssh-keygen openssl; do
    cp "$tmp/bin/podman" "$tmp/bin/$tool"
done
cat > "$tmp/bin/git" <<'GIT'
#!/bin/bash
[[ "$*" = --version ]] || exit 1
printf '%s\n' "${FIXTURE_GIT_VERSION:-git version 2.34.0}"
exit "${FIXTURE_GIT_STATUS:-0}"
GIT
chmod 755 "$tmp/bin/git"
# The dispatcher fixture models a Linux host even in the macOS portable gate.
# shellcheck disable=SC2016 # The fixture expands its own environment.
printf '#!/bin/bash\nprintf "%%s\\n" "${FIXTURE_HOST_OS:-Linux}"\n' > "$tmp/bin/uname"
chmod 755 "$tmp/bin/uname"
for suite in integration/build-checkout integration/wrapper-images integration/lifecycle-state e2e/headless e2e/relay; do
    # shellcheck disable=SC2016 # Generated fixture expands its own environment.
    printf '#!/bin/bash\nprintf "%%s|%%s\\n" "%s" "$*" >> "$SUITE_TRACE"\n[[ ${FIXTURE_FAILED_SUITE:-} != "%s" ]]\n' \
        "$suite" "$suite" > "$tmp/tree/tests/$suite.sh"
done
mkdir -p "$tmp/tree/tests/ci"
cp "$ROOT/tests/ci/capture-step.sh" "$tmp/tree/tests/ci/"
cat > "$tmp/tree/tests/lib/image_sessions.py" <<'PYTHON'
import os, sys
from pathlib import Path
suite = Path(__file__).stem
with open(os.environ["SUITE_TRACE"], "a") as trace:
    print(suite + "|" + " ".join(sys.argv[1:]), file=trace)
sys.exit(int(os.environ.get("FIXTURE_FAILED_SUITE") == suite))
PYTHON
cp "$tmp/tree/tests/lib/image_sessions.py" "$tmp/tree/tests/ci/compare-downloaders.py"
export SUITE_TRACE="$tmp/suites"
for option in --help -h; do
    bash "$tmp/tree/tests/run" "$option" > "$tmp/help"
    grep -Fxq 'Usage: run [dev [SUITE ...]|GATE ...]' "$tmp/help" || fail 'help usage missing'
    grep -Eq '^  relay +Prepare test images' "$tmp/help" || fail 'relay help missing'
    if grep -q '^\[' "$tmp/help"; then fail 'help contains timestamps'; fi
    [[ ! -s "$SUITE_TRACE" ]] || fail 'help executed a suite'
done
pass 'help prints without timestamps or test execution'
PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" runtime > "$tmp/output"
[[ $(wc -l < "$SUITE_TRACE") -eq 5 ]] || fail 'default runtime build and suite count'
if grep -q lifecycle "$SUITE_TRACE"; then fail 'matrix assertions overlap runtime'; fi
: > "$SUITE_TRACE"
PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" matrix > "$tmp/output"
printf 'scripts/build-programs|--local\nintegration/wrapper-images|--prepare-only debian\nintegration/lifecycle-state|\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'matrix must prepare only its images and run its own assertions'
: > "$SUITE_TRACE"
PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" relay > "$tmp/output"
printf 'scripts/build-programs|--local\ne2e/relay|--prepare-only\ne2e/relay|\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'relay must prepare its own images and run its own assertions'
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" FIXTURE_FAILED_SUITE=e2e/relay bash "$tmp/tree/tests/run" relay > "$tmp/output" 2>&1; then
    fail 'relay accepted failed image preparation'
fi
printf 'scripts/build-programs|--local\ne2e/relay|--prepare-only\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'relay ran after failed image preparation'
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" runtime-full > "$tmp/output" 2>&1; then fail 'removed runtime-full alias accepted'; fi
grep -Eq 'unknown test gate: runtime-full .*relay' "$tmp/output" || fail 'gate error omitted relay'
[[ ! -s "$SUITE_TRACE" ]] || fail 'suite ran before option validation'
pass 'runtime and matrix own separate assertions; matrix prepares its own images'
if PATH="$tmp/bin:$PATH" FIXTURE_BUILD_STATUS=42 bash "$tmp/tree/tests/run" runtime > "$tmp/output" 2>&1; then
    fail 'runtime accepted a failed helper build'
fi
[[ $(cat "$SUITE_TRACE") = 'scripts/build-programs|--local' ]] || fail 'runtime ran after a failed helper build'
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" FIXTURE_BUILD_STATUS=42 GITHUB_ACTIONS=true \
    JAILBOX_TEST_LOG_ACTIVE=false JAILBOX_TEST_LOG_SCRIPT='' \
    bash "$tmp/tree/tests/run" portable > "$tmp/output" 2>&1; then
    fail 'portable accepted a failed helper build'
fi
[[ $(cat "$SUITE_TRACE") = 'scripts/build-programs|--local' ]] || fail 'portable ran after a failed helper build'
logs=("$tmp/tree"/testlog/*/portable/gate.log)
[[ ${#logs[@]} = 1 && -f "${logs[0]}" ]] || fail 'early portable failure has no uploaded gate log'
grep -Eq 'FAIL +portable/build-programs' "${logs[0]}" || fail 'gate log lost early failure'
: > "$SUITE_TRACE"
GITHUB_ACTIONS=true GITHUB_STEP_SUMMARY="$tmp/summary" JAILBOX_TEST_LOG_ACTIVE=false JAILBOX_TEST_LOG_SCRIPT='' \
    PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" runtime > "$tmp/ci-output"
grep -Fxq '| runtime | 6 | 0 | 0s |' "$tmp/summary" || \
    grep -Eq '^\| runtime \| 6 \| 0 \| [0-9]+s \|$' "$tmp/summary"
grep -Eq '^\[[0-9:]+\] jailbox tests .* UTC$' "$tmp/ci-output"
grep -Fxq 'compare-downloaders|runtime' "$SUITE_TRACE" || fail 'missing CI downloader comparison'
pass 'CI gate summary and compact UTC console timestamps'
: > "$SUITE_TRACE"


# The default dispatch includes every gate once, with relay last.
mkdir -p "$tmp/tree/scripts" "$tmp/tree/tests/unit" "$tmp/tree/tests/harness/parallel" "$tmp/tree/tests/harness/exclusive" "$tmp/tree/tests/portable" "$tmp/tree/tests/ci"
for suite in scripts/lint scripts/check-go scripts/gen-tested-matrix tests/portable/smoke tests/e2e/editor-smoke tests/ci/check-minimum-git; do
    # shellcheck disable=SC2016 # Generated fixture expands its own environment.
    printf '#!/bin/bash\nprintf "%%s|%%s\\n" "%s" "$*" >> "$SUITE_TRACE"\n[[ ${FIXTURE_FAILED_SUITE:-} != "%s" ]]\n' \
        "$suite" "$suite" > "$tmp/tree/$suite.sh"
done
cat > "$tmp/tree/scripts/lib/public_api.py" <<'PYTHON'
import os, sys
with open(os.environ["SUITE_TRACE"], "a") as trace:
    print("scripts/lib/public_api|" + " ".join(sys.argv[1:]), file=trace)
PYTHON
cp "$tmp/bin/podman" "$tmp/bin/shellcheck"
# shellcheck disable=SC2016 # The fixture expands its own environment.
printf '#!/bin/bash\nprintf "ruff|%%s\\n" "$*" >> "$SUITE_TRACE"\n' > "$tmp/bin/ruff"
chmod 755 "$tmp/bin/ruff"
cp "$tmp/bin/podman" "$tmp/bin/code"

# CI retries gate failures, including the image build exercised by the gate.
# A failed helper build happens before the gate tests start.
for failed_suite in build images editor-smoke; do
    : > "$tmp/gate-output"
    case "$failed_suite" in
        build) failure=FIXTURE_BUILD_STATUS=42 ;;
        images) failure=FIXTURE_FAILED_SUITE=integration/wrapper-images ;;
        editor-smoke) failure=FIXTURE_FAILED_SUITE=tests/e2e/editor-smoke ;;
    esac
    if env "$failure" GITHUB_ACTIONS=true GITHUB_OUTPUT="$tmp/gate-output" \
        PATH="$tmp/bin:$PATH" DISPLAY=:fixture JAILBOX_EDITOR=code \
        bash "$tmp/tree/tests/run" editor > "$tmp/output" 2>&1; then
        fail "editor gate accepted a failure in $failed_suite"
    fi
    if [[ $failed_suite == build ]]; then
        [[ ! -s "$tmp/gate-output" ]] || fail "classified $failed_suite as a test failure"
    else
        grep -Fxq 'test_failed=true' "$tmp/gate-output" || fail "missing test failure output for $failed_suite"
    fi
done
pass 'editor gate failures include image builds and exclude helper preparation'
: > "$SUITE_TRACE"

PATH="$tmp/bin:$PATH" DISPLAY=:fixture JAILBOX_EDITOR=code bash "$tmp/tree/tests/run" > "$tmp/output"
cat > "$tmp/expected" <<'EXPECTED'
scripts/check-go|
scripts/lint|
ruff|check --no-cache .
ruff|format --no-cache --check .
scripts/build-programs|--local
go|test -mod=readonly -count=1 ./...
go|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault
go|build -mod=readonly ./internal/... ./host/frontend/...
scripts/gen-tested-matrix|--check
scripts/lib/public_api|--check
scripts/build-programs|--matrix-core
scripts/build-programs|--wrapper-tests
tests/portable/smoke|
scripts/build-programs|--local
integration/build-checkout|
integration/wrapper-images|
e2e/headless|
image_sessions|
scripts/build-programs|--local
integration/wrapper-images|--prepare-only debian
integration/lifecycle-state|
scripts/build-programs|--local
integration/wrapper-images|--prepare-only debian fedora
tests/e2e/editor-smoke|
scripts/build-programs|--local
e2e/relay|--prepare-only
e2e/relay|
EXPECTED
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'default gate order or suite ownership'
: > "$SUITE_TRACE"
cat > "$tmp/missing-setsid" <<'ENVIRONMENT'
command() {
    if [[ "$*" = '-v setsid' ]]; then return 1; fi
    builtin command "$@"
}
ENVIRONMENT
if PATH="$tmp/bin:$PATH" DISPLAY=:fixture JAILBOX_EDITOR=code BASH_ENV="$tmp/missing-setsid" \
    bash "$tmp/tree/tests/run" > "$tmp/output" 2>&1; then fail 'missing matrix prerequisite accepted'; fi
grep -Fq 'setsid is required for the matrix gate' "$tmp/output" || fail 'missing prerequisite diagnosis'
[[ ! -s "$SUITE_TRACE" ]] || fail 'gate ran before matrix prerequisite validation'
cat > "$tmp/missing-relay-tool" <<'ENVIRONMENT'
command() {
    if [[ "$*" = "-v $FIXTURE_MISSING_TOOL" ]]; then return 1; fi
    builtin command "$@"
}
ENVIRONMENT
for tool in podman git ssh ssh-agent ssh-add ssh-keygen openssl; do
    if PATH="$tmp/bin:$PATH" FIXTURE_MISSING_TOOL="$tool" BASH_ENV="$tmp/missing-relay-tool" \
        bash "$tmp/tree/tests/run" lint relay > "$tmp/output" 2>&1; then fail "missing relay prerequisite $tool accepted"; fi
    grep -Fq "$tool is required for the relay gate" "$tmp/output" || fail 'missing relay prerequisite diagnosis'
    [[ ! -s "$SUITE_TRACE" ]] || fail 'gate ran before relay prerequisite validation'
done
if PATH="$tmp/bin:$PATH" FIXTURE_HOST_OS=Darwin bash "$tmp/tree/tests/run" lint relay > "$tmp/output" 2>&1; then
    fail 'non-Linux relay host accepted'
fi
grep -Fq 'Linux is required for the relay gate' "$tmp/output" || fail 'missing relay OS diagnosis'
[[ ! -s "$SUITE_TRACE" ]] || fail 'gate ran before relay OS validation'
if PATH="$tmp/bin:$PATH" FIXTURE_GIT_VERSION='git version 2.33.9' bash "$tmp/tree/tests/run" lint relay > "$tmp/output" 2>&1; then
    fail 'unsupported relay Git version accepted'
fi
grep -Fq 'host Git 2.34 or newer is required for the relay gate' "$tmp/output" || fail 'missing relay Git version diagnosis'
[[ ! -s "$SUITE_TRACE" ]] || fail 'gate ran before relay Git version validation'
if PATH="$tmp/bin:$PATH" FIXTURE_GIT_STATUS=42 bash "$tmp/tree/tests/run" lint relay > "$tmp/output" 2>&1; then
    fail 'failed relay Git version probe accepted'
fi
grep -Fq 'could not determine host Git version for the relay gate' "$tmp/output" || fail 'missing relay Git probe diagnosis'
[[ ! -s "$SUITE_TRACE" ]] || fail 'gate ran after failed relay Git version probe'
pass 'all six gates run once in order and prerequisites fail before any suite'

# The minimum-Git check runs just in the current-Bash Linux CI job.
for host_os in Linux Darwin; do
    : > "$SUITE_TRACE"
    GITHUB_ACTIONS=true FIXTURE_HOST_OS="$host_os" PATH="$tmp/bin:$PATH" \
        bash "$tmp/tree/tests/run" portable > "$tmp/output"
    if [[ "$host_os" = Linux && ${BASH_VERSINFO[0]} -ge 5 ]]; then
        grep -Fxq 'tests/ci/check-minimum-git|' "$SUITE_TRACE" || fail 'Linux CI omitted minimum Git'
    elif grep -Fxq 'tests/ci/check-minimum-git|' "$SUITE_TRACE"; then
        fail "minimum Git ran on $host_os with Bash $BASH_VERSION"
    fi
done
pass 'minimum Git runs only in the current-Bash Linux CI job'

# Development selection uses real discovery/pool/supervision in this small tree.
sed 's@tests/portable/smoke@tests/portable/syntax@g' "$tmp/tree/tests/portable/smoke.sh" > "$tmp/tree/tests/portable/syntax.sh"
printf 'slow.sh\nharness-slow.sh\n' > "$tmp/tree/tests/lib/dev-exclude.txt"
for suite in fast slow new harness-fast harness-slow; do
    group=unit
    [[ $suite != harness-* ]] || group=harness/parallel
    [[ $suite != harness-slow ]] || group=harness/exclusive
    # shellcheck disable=SC2016 # The fixture expands its own environment.
    printf '#!/bin/bash\nprintf "%%s\\n" "%s" >> "$SUITE_TRACE"\n' "$suite" > "$tmp/tree/tests/$group/$suite.sh"
done
: > "$SUITE_TRACE"
PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" dev > "$tmp/output"
printf 'scripts/build-programs|--check-platforms\nscripts/check-go|\ngo|test -mod=readonly -count=1 ./...\ngo|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault\ngo|darwin|vet -mod=readonly ./...\ngo|build -mod=readonly ./internal/... ./host/frontend/...\ntests/portable/syntax|\nscripts/lint|--worktree\nruff|check --no-cache .\nruff|format --no-cache --check .\nscripts/gen-tested-matrix|--check\nscripts/lib/public_api|--check\nscripts/build-programs|--matrix-core\nscripts/build-programs|--wrapper-tests\nfast\nnew\nharness-fast\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'dev defaults, discovery, or phase ownership'
grep -Fq 'Development checks passed — partial coverage' "$tmp/output"
[[ $(grep -Ec 'PASS +dev/' "$tmp/output") = 12 ]] || fail 'wrong dev result labels'
: > "$SUITE_TRACE"
PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" dev slow slow.sh fast harness-slow > "$tmp/output"
printf 'scripts/build-programs|--check-platforms\nscripts/check-go|\ngo|test -mod=readonly -count=1 ./...\ngo|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault\ngo|darwin|vet -mod=readonly ./...\ngo|build -mod=readonly ./internal/... ./host/frontend/...\ntests/portable/syntax|\nscripts/lint|--worktree\nruff|check --no-cache .\nruff|format --no-cache --check .\nscripts/gen-tested-matrix|--check\nscripts/lib/public_api|--check\nscripts/build-programs|--matrix-core\nscripts/build-programs|--wrapper-tests\nfast\nnew\nslow\nharness-fast\nharness-slow\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'explicit additions were omitted or duplicated'
[[ $(grep -Ec 'PASS +dev/' "$tmp/output") = 14 ]] || fail 'wrong explicit-suite result labels'
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" FIXTURE_HOST_OS=Darwin FIXTURE_CROSS_VET_STATUS=42 bash "$tmp/tree/tests/run" dev > "$tmp/output" 2>&1; then
    fail 'dev accepted a failed cross-platform Go vet'
fi
grep -Eq 'FAIL +dev/go-cross-vet' "$tmp/output"
printf 'scripts/build-programs|--check-platforms\nscripts/check-go|\ngo|test -mod=readonly -count=1 ./...\ngo|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault\ngo|linux|vet -mod=readonly ./...\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'dev missed Linux vet on macOS or continued after failure'
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" FIXTURE_WINDOWS_BUILD_STATUS=42 bash "$tmp/tree/tests/run" dev > "$tmp/output" 2>&1; then
    fail 'dev accepted a failed Windows frontend and shared-package build'
fi
grep -Eq 'FAIL +dev/windows-shared-build' "$tmp/output"
printf 'scripts/build-programs|--check-platforms\nscripts/check-go|\ngo|test -mod=readonly -count=1 ./...\ngo|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault\ngo|darwin|vet -mod=readonly ./...\ngo|build -mod=readonly ./internal/... ./host/frontend/...\n' > "$tmp/expected"
cmp "$tmp/expected" "$SUITE_TRACE" || fail 'dev continued after a failed Windows frontend and shared-package build'
: > "$SUITE_TRACE"
if bash "$tmp/tree/tests/run" dev missing > "$tmp/output" 2>&1; then fail 'unknown dev suite accepted'; fi
[[ ! -s "$SUITE_TRACE" ]] || fail 'dev started before validating selection'
# A failed selected suite must fail dev and never print a success summary.
printf '#!/bin/bash\nexit 42\n' > "$tmp/tree/tests/unit/slow.sh"
if PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" dev slow > "$tmp/output" 2>&1; then fail 'dev swallowed suite failure'; fi
if grep -q 'Development checks passed' "$tmp/output"; then fail 'dev reported false success'; fi
# Full portable ignores dev exclusions and still discovers both groups.
if PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" portable > "$tmp/output" 2>&1; then fail 'portable omitted excluded suite'; fi
grep -Eq 'FAIL +portable/unit/slow' "$tmp/output"
# Harness failures also fail the gate before distribution starts.
printf '#!/bin/bash\nexit 0\n' > "$tmp/tree/tests/unit/slow.sh"
printf '#!/bin/bash\nexit 42\n' > "$tmp/tree/tests/harness/exclusive/harness-slow.sh"
: > "$SUITE_TRACE"
if PATH="$tmp/bin:$PATH" bash "$tmp/tree/tests/run" portable > "$tmp/output" 2>&1; then fail 'portable omitted excluded harness suite'; fi
grep -Eq 'FAIL +portable/harness/exclusive/harness-slow' "$tmp/output"
if grep -Fq 'tests/portable/smoke' "$SUITE_TRACE"; then fail 'distribution ran after harness failure'; fi
pass 'dev discovery, explicit additions, failure propagation, and full portable membership'
