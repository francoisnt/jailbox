#!/bin/bash
# Bounded, independently owned lifecycle workers. Requires wrapper preparation.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/logging.sh
source "$ROOT/tests/lib/logging.sh"
test_log_entrypoint "$ROOT/tests/integration/lifecycle-state.sh" "$@"
# shellcheck source=tests/lib/resource-ledger.sh
source "$ROOT/tests/lib/resource-ledger.sh"
# shellcheck source=tests/lib/lifecycle-matrix.sh
source "$ROOT/tests/lib/lifecycle-matrix.sh"
# shellcheck source=tests/lib/lifecycle-jobs.sh
source "$ROOT/tests/lib/lifecycle-jobs.sh"
# shellcheck source=scripts/lib/process-pool.sh
source "$ROOT/scripts/lib/process-pool.sh"
validate_lifecycle_contracts

die() { test_progress_complete 'FAIL [lifecycle-pool]: %s\n' "$*" >&2; exit 1; }
export LIFECYCLE_SAMPLE_MODE=false
LIFECYCLE_SAMPLE_SIZE=50
case "$#:${1:-}" in
    0:) ;;
    1:--sample-50) LIFECYCLE_SAMPLE_MODE=true ;;
    1:--sample-150) LIFECYCLE_SAMPLE_MODE=true; LIFECYCLE_SAMPLE_SIZE=150 ;;
    *) die 'usage: tests/integration/lifecycle-state.sh [--sample-50|--sample-150]' ;;
esac
# INDEX/COUNT runs one deterministic share of the full matrix, for CI machines.
SHARD=${JAILBOX_LIFECYCLE_SHARD:-}
if [[ -n "$SHARD" ]]; then
    if [[ ! "$SHARD" =~ ^([1-9][0-9]?)/([1-9][0-9]?)$ ]] || ((BASH_REMATCH[1] > BASH_REMATCH[2])); then
        die 'JAILBOX_LIFECYCLE_SHARD must be INDEX/COUNT with 1 <= INDEX <= COUNT <= 99'
    fi
    [[ "$LIFECYCLE_SAMPLE_MODE" = false ]] || die 'lifecycle samples cannot be sharded'
fi
if [[ -n ${JAILBOX_LIFECYCLE_JOBS:-} ]]; then
    WORKERS=$JAILBOX_LIFECYCLE_JOBS
    WORKER_SELECTION="explicit override"
else
    resources=$(worker_host_resources) || die 'could not inspect worker resources'
    IFS="|" read -r AVAILABLE_CPUS AVAILABLE_MEMORY <<< "$resources"
    WORKERS=$(lifecycle_worker_budget "$AVAILABLE_CPUS" "$AVAILABLE_MEMORY")
    WORKER_SELECTION="auto: $AVAILABLE_CPUS CPUs, $((AVAILABLE_MEMORY / 1024)) MiB available; budget 2 CPUs + 2048 MiB per worker, reserve 1024 MiB"
fi
[[ "$WORKERS" =~ ^([1-9]|1[0-6])$ ]] || die 'JAILBOX_LIFECYCLE_JOBS must be 1 through 16'
for tool in podman ssh ssh-keygen git setsid python3; do
    command -v "$tool" >/dev/null || die "$tool is required"
done
[[ $(uname -s) = Linux ]] || die 'Linux is required'
podman image exists jailbox-test-debian || die 'run wrapper-images.sh first'
# Like the prepared development wrapper, keep the proxy cache image tagged
# independently of worker projects. Otherwise one worker's --clean can delete
# the image while another worker is committing a cached build of it.
prepare_proxy_image() (
    build=$(mktemp -d) || return 1
    trap 'rm -rf -- "$build"' EXIT
    bash "$ROOT/scripts/build-programs.sh" --wrapper-tests "$build/wrapper.test" || return 1
    "$build/wrapper.test" -test.run '^TestWrapperProxy$' -- "$ROOT/src" || return 1
)
prepare_proxy_image || die 'could not prepare proxy image'
LIFECYCLE_STARTED=$SECONDS
test_suite_directory "$ROOT" matrix lifecycle || die 'could not create log directory'
RUN=$TEST_SUITE_LOG_DIR
mkdir -p "$RUN/claims" "$RUN/done"
lifecycle_jobs > "$RUN/catalog"
if [[ "$LIFECYCLE_SAMPLE_MODE" = true ]]; then
    lifecycle_select_sample "$RUN" "$LIFECYCLE_SAMPLE_SIZE" || die 'could not select the requested sample'
    # Fixed defaults make samples reproducible while starting long work early.
    lifecycle_order_jobs "$RUN/catalog" /dev/null > "$RUN/jobs"
    printf 'Lifecycle sample: %s declared cases; partial coverage\n' "$LIFECYCLE_SAMPLE_SIZE"
    printf 'Each observed state checks status, connection-info, exec, and shell (with a PTY).\n'
else
    TIMINGS=${JAILBOX_LIFECYCLE_TIMINGS:-$ROOT/tests/lib/lifecycle/timings}
    [[ -r "$TIMINGS" ]] || die "cannot read timing history: $TIMINGS"
    lifecycle_fixed_cases > "$RUN/expected-fixed"
    if [[ -n "$SHARD" ]]; then
        all_jobs=$(wc -l < "$RUN/catalog") || die 'could not count lifecycle jobs'
        lifecycle_select_shard "$RUN" "${SHARD%/*}" "${SHARD#*/}" "$TIMINGS" || die 'could not select the lifecycle shard'
        printf 'Lifecycle shard %s: %s of %s jobs\n' "$SHARD" "$(wc -l < "$RUN/catalog")" "$all_jobs"
    fi
    lifecycle_order_jobs "$RUN/catalog" "$TIMINGS" > "$RUN/jobs"
fi
export JAILBOX_TEST_LEDGER_DIR="${JAILBOX_TEST_LEDGER_DIR:-${XDG_STATE_HOME:-$HOME/.local/state}/jailbox-test-ledger}"
ledger_begin_run lifecycle-pool
export LIFECYCLE_POOL_LEDGER="$LEDGER_FILE"
ledger_prune_stale_runs

declare -a fixtures=() worker_logs=()
declare -A used_subnets=()
pool_cleanup() {
    local result=$? log child_ledger fixture safe=true
    trap - EXIT
    process_pool_cancel || result=1
    test_progress_complete
    # Also covers cancellation between registration and recording the PID in
    # the process pool, and CLIs orphaned by an unexpectedly killed worker.
    if [[ $(ledger_file_state "$LEDGER_FILE" owners) != ended ]]; then safe=false; fi
    for log in "${worker_logs[@]}"; do
        [[ -f "$log/ledger" ]] || continue
        IFS= read -r child_ledger < "$log/ledger"
        if [[ -f "$child_ledger" && $(ledger_file_state "$child_ledger") != ended ]]; then safe=false; fi
    done
    if [[ "$safe" = true ]]; then
        if [[ -n "$matrix_bin" ]]; then rm -rf -- "$matrix_bin" || result=1; fi
        ledger_sweep_own_run
        for log in "${worker_logs[@]}"; do
            [[ -f "$log/ledger" ]] || continue
            IFS= read -r child_ledger < "$log/ledger"
            ledger_sweep_file "$child_ledger" 'lifecycle worker' || result=1
        done
        if [[ ! -f "$LEDGER_FILE" ]]; then
            for fixture in "${fixtures[@]}"; do rm -rf -- "$fixture"; done
        else
            result=1
        fi
    else
        printf 'A lifecycle CLI is still active; preserving its resources and ledger.\n' >&2
        result=1
    fi
    local elapsed=$((SECONDS - LIFECYCLE_STARTED)) summary="$RUN/run-summary"
    if [[ "$LIFECYCLE_SAMPLE_MODE" = true ]]; then summary="$RUN/sample-summary"; fi
    {
        printf 'workers=%s\nelapsed_seconds=%s\nexit_status=%s\n' "$WORKERS" "$elapsed" "$result"
        if [[ -n "$SHARD" ]]; then printf 'shard=%s\n' "$SHARD"; fi
    } > "$summary" || result=1
    printf 'Lifecycle elapsed including setup and cleanup: %ss; summary: %s\n' "$elapsed" "$summary"
    exit "$result"
}
matrix_bin=''
trap pool_cleanup EXIT
trap 'exit 1' HUP INT TERM
matrix_bin=$(mktemp -d /tmp/jailbox-matrix.XXXXXXXX) || die 'could not create matrix binary directory'
export LIFECYCLE_MATRIX_CORE="$matrix_bin/jailbox-core"
bash "$ROOT/scripts/build-programs.sh" --matrix-core "$LIFECYCLE_MATRIX_CORE" || die 'could not build matrix core'

# Reserve disjoint first/fallback subnet pairs
# within this pool. Subnets already used on the host also count as taken: an
# occupied first choice adds a fallback attempt to that worker's launch trace,
# so pieces of a split sweep would record different operations.
host_network_names=$(podman network ls --format '{{.Name}}') || die 'could not list host networks'
if [[ -n "$host_network_names" ]]; then
    mapfile -t host_networks <<< "$host_network_names"
    host_subnets=$(podman network inspect "${host_networks[@]}") || die 'could not inspect host networks'
    while IFS= read -r octet; do
        if ((10#$octet >= 1 && 10#$octet <= 200)); then used_subnets[$((10#$octet - 1))]=true; fi
    done < <(grep -oE '"10\.240\.[0-9]{1,3}\.0/24"' <<< "$host_subnets" | sed -E 's/^"10\.240\.([0-9]+)\..*/\1/')
fi
for ((slot=1; slot<=WORKERS; slot++)); do
    for ((attempt=1; ; attempt++)); do
        [[ "$attempt" -le 100 ]] || die 'could not allocate distinct worker identities with free subnets'
        fixture=$(mktemp -d /tmp/jailbox-e2e-lifecycle.XXXXXXXX)
        fixture=$(cd "$fixture" && pwd -P)
        offset=$(jailbox_project_hash_port_offset "$(jailbox_project_hash_for_path "$fixture/project")")
        subnet=$((offset % 200))
        fallback=$(((subnet + 7) % 200))
        if [[ -z ${used_subnets[$subnet]-} && -z ${used_subnets[$fallback]-} ]]; then break; fi
        rm -rf -- "$fixture"
    done
    used_subnets[$subnet]=true
    used_subnets[$fallback]=true
    fixtures+=("$fixture")
    log="$RUN/worker-$slot"
    mkdir -p "$log"
    worker_logs+=("$log")
    ledger_record_project_resources "$fixture/project"
    prefix=$(jailbox_resource_prefix_for_path "$fixture/project")
    ledger_record network "$prefix-fixture-extra"
done

launch_worker() { exec bash "$ROOT/tests/lib/lifecycle-worker.sh" "$@"; }
register_worker() {
    ledger_start_worker launch_worker "$@" || return 1
    PROCESS_POOL_LAUNCHED_PID=$LEDGER_WORKER_PID
}
matrix_progress_last=-15
matrix_drain_last=-1
matrix_failed=0
matrix_progress() {
    local log progress
    if ((SECONDS != matrix_drain_last)); then
        matrix_drain_last=$SECONDS
        for log in "${worker_logs[@]}"; do test_log_drain "$log/worker.log" matrix "" || return 1; done
    fi
    test_progress_due "$matrix_progress_last" "$SECONDS" || return 0
    matrix_progress_last=$SECONDS
    progress=$(lifecycle_progress "$RUN") || return 1
    progress=${progress#Progress: }
    progress=${progress%% |*}
    printf 'Progress: Matrix: %s · %s running · %s failed · %ss\n' \
        "$progress" "${#PROCESS_POOL_LABELS[@]}" "$matrix_failed" "$((SECONDS - LIFECYCLE_STARTED))"
}
report_worker() {
    local log=${worker_logs[$1-1]}
    test_log_drain "$log/worker.log" matrix "" || return 1
    if [[ "$2" != 0 ]]; then
        if [[ ! -e "$RUN/stop" ]]; then
            : > "$RUN/stop" || return 1
            printf 'Lifecycle: a worker failed; other workers finish their current job and stop.\n'
        fi
        matrix_failed=$((matrix_failed + 1))
        test_log_result FAIL "matrix/worker-$1 (exit $2)" "$3"
        if [[ -f "$log/worker.log" ]]; then
            test_log_group "matrix/worker-$1" "$log/worker.log"
        else
            printf 'WARN  matrix/worker-%s produced no transcript\n' "$1"
        fi
    fi
}
printf 'Lifecycle: %s jobs, %s workers; logs: %s\n' "$(wc -l < "$RUN/jobs")" "$WORKERS" "$RUN"
printf 'Worker selection: %s\n' "$WORKER_SELECTION"
lifecycle_progress "$RUN"
process_pool_init "$WORKERS" report_worker matrix_progress
for ((slot=0; slot<WORKERS; slot++)); do
    process_pool_submit "$((slot + 1))" register_worker "$RUN" "${worker_logs[$slot]}" "${fixtures[$slot]}" || die 'could not register worker'
done
result=0
process_pool_wait || result=1
for log in "${worker_logs[@]}"; do test_log_close "$log/worker.log"; done
# Per-job files are written only after success; retain timings even on failure.
find "$RUN/done" -type f -exec cat {} + | LC_ALL=C sort > "$RUN/timings"
cut -d '|' -f1 "$RUN/catalog" | LC_ALL=C sort > "$RUN/expected-jobs"
cut -d '|' -f1 "$RUN/timings" | LC_ALL=C sort > "$RUN/completed-jobs"
cmp -s "$RUN/expected-jobs" "$RUN/completed-jobs" || result=1
cat "$RUN/expected-fixed" "$RUN"/worker-*/expected-faults | LC_ALL=C sort > "$RUN/expected-cases" || result=1
cat "$RUN"/worker-*/cases | LC_ALL=C sort > "$RUN/case-timings" || result=1
cut -d '|' -f1 "$RUN/case-timings" | LC_ALL=C sort > "$RUN/completed-cases"
cmp -s "$RUN/expected-cases" "$RUN/completed-cases" || result=1
lifecycle_check_piece_traces "$RUN" || result=1
# A shard holds only some sweeps; CI checks focused sweeps across all shards.
if [[ "$result" = 0 && "$LIFECYCLE_SAMPLE_MODE" = false && -z "$SHARD" ]]; then
    lifecycle_check_focused_traces "$RUN" || result=1
fi
test_progress_complete 'Lifecycle: %s/%s cases completed; timings: %s/timings\n' \
    "$(wc -l < "$RUN/completed-cases")" "$(wc -l < "$RUN/expected-cases")" "$RUN"
[[ "$result" = 0 ]] || die "worker failure or incomplete coverage; inspect $RUN"
if [[ "$LIFECYCLE_SAMPLE_MODE" = true ]]; then
    printf 'Lifecycle %s-case sample passed (partial coverage); logs: %s\n' "$LIFECYCLE_SAMPLE_SIZE" "$RUN"
else
    if [[ -n "$SHARD" ]]; then
        printf 'Lifecycle constructed-state matrix shard %s passed (partial coverage); logs: %s\n' "$SHARD" "$RUN"
    else
        printf 'Lifecycle constructed-state matrix passed; logs: %s\n' "$RUN"
    fi
fi
