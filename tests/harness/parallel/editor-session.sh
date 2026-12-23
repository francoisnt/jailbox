#!/bin/bash
# shellcheck disable=SC2030,SC2031 # Each scenario intentionally isolates its clock.
# Exercise editor lifecycle guards without a display or remote server.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
# Source the same guarded runner used by stage workers, then install test stubs.
# Runner is checked separately; this fixture replaces its dependencies.
# shellcheck source=/dev/null
source "$ROOT/tests/e2e/editor-smoke.sh"

# Run a conditional stage with a disposable launcher. A successful EXIT
# cleanup must not turn either failed close into a successful worker exit.
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/src"
ln -s /usr/bin/true "$tmp/src/jailbox"
ln -s "$ROOT/tests" "$tmp/tests"
# shellcheck disable=SC2329,SC2034 # Stubs and state consumed by the sourced runner.
(
    JAILBOX_DIR=$tmp LOG_DIR=$tmp
    unset JAILBOX_KEEP_FAILED
    ledger_record_project_resources() { :; }
    jailbox_container_name() { echo sandbox; }
    write_fixture() { :; }
    seed_editor_server_cache() { :; }
    editor_stage_machine_policy() { :; }
    editor_bin() { echo /test/code; }
    wait_for_remote_editor_ready() { :; }
    capture_editor_server_cache() { :; }
    install_proof_extension() { echo install >> "$tmp/events"; }
    activate_proof_extension() { echo open >> "$tmp/events"; }
    wait_for_task_result() { :; }
    validate_task_result() { :; }
    validate_proof() { :; }
    verify_editor_settings() { :; }
    verify_editor_workflows() { :; }
    collect_failure_diagnostics() { echo diagnostics >> "$tmp/events"; }
    cleanup_editor_workspace() {
        closes=$((closes + 1))
        echo close >> "$tmp/events"
        [[ $closes != "$failure_at" ]] || return 27
    }
    cleanup_stage() {
        echo cleanup >> "$tmp/events"
        rm -rf -- "$1"
    }
    for failure_at in 1 2; do
        closes=0 status=0
        : > "$tmp/events"
        (run_editor_stage fedora "$tmp" 1 1) > "$tmp/output" 2>&1 || status=$?
        expected=$'close\ndiagnostics\nclose\ncleanup'
        if [[ $failure_at = 2 ]]; then expected=$'close\ninstall\nopen\n'"$expected"; fi
        if [[ $status != 1 || $(cat "$tmp/events") != "$expected" ]]; then
            cat "$tmp/output" "$tmp/events" >&2
            exit 1
        fi
    done
)
printf 'PASS: conditional editor stages propagate bootstrap and final shutdown failures\n'

fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

jailbox_editor_user_data() { printf '/test/editor-profile\n'; }
editor_profile_pids() { :; }
close_editor_workspace() { fail 'cleanup launched an absent editor'; }
terminate_editor_profile() { fail 'cleanup tried to kill an absent editor'; }
cleanup_editor_workspace /test/project sandbox
cleanup_editor_workspace /test/project sandbox

# A forced shutdown must finish before another window can be launched. Failed
# process inspection is an error, never proof that the editor has exited.
# shellcheck disable=SC2329 # Stubs are called by the sourced cleanup function.
(
    unset SECONDS # Make the clock entirely deterministic.
    sleep() { polls=$((polls + 1)); SECONDS=$((SECONDS + 1)); }
    close_editor_workspace() { closed=1; }
    terminate_editor_profile() { forced=1; grace=$polls; exit_at=$((SECONDS + 2)); }
    editor_profile_pids() {
        [[ $scenario != inspection ]] || return 27
        if [[ $scenario == graceful && $closed == 1 ]]; then return 0; fi
        if [[ $scenario == forced && $forced == 1 && $SECONDS -ge $exit_at ]]; then return 0; fi
        printf '101\n102\n'
    }
    for scenario in graceful forced stuck inspection; do
        closed=0 forced=0 exit_at=0 polls=0 grace=0 SECONDS=0
        status=0
        cleanup_editor_workspace /test/project sandbox || status=$?
        case $scenario in
            graceful) [[ $status == 0 && $forced == 0 ]] ;;
            forced) [[ $status == 0 && $forced == 1 && $grace == 2 && $SECONDS -ge $exit_at ]] ;;
            stuck) [[ $status != 0 && $forced == 1 && $grace == 2 && $polls == 12 ]] ;;
            inspection) [[ $status != 0 && $closed == 0 && $forced == 0 ]] ;;
        esac
    done
)

# Advance the polling deadline without sleeping. Old records, even after log
# rotation removes some of them, must never count as a fresh connection.
sleep() { SECONDS=$((SECONDS + 1)); }
ready_at=0
remote_editor_connections() {
    if (( SECONDS < ready_at )); then printf 'partial\n'; return 1; fi
    printf '%s\n' "$records"
}
baseline=$'connection-a Launched Extension Host Process 100\nconnection-b Launched Extension Host Process 200'
records=$baseline
if wait_for_remote_editor_ready /test/project sandbox 1 "$baseline"; then
    fail 'accepted stale connection records'
fi
records=''
if wait_for_remote_editor_ready /test/project sandbox 1 "$baseline"; then
    fail 'accepted empty connection records'
fi
records='connection-b Launched Extension Host Process 200'
if wait_for_remote_editor_ready /test/project sandbox 1 "$baseline"; then
    fail 'accepted log rotation as a fresh connection'
fi
records='connection-c Launched Extension Host Process 300'
wait_for_remote_editor_ready /test/project sandbox 1 "$baseline" || fail 'rejected a new connection'
wait_for_remote_editor_ready /test/project sandbox 1 || fail 'rejected initial attachment'

# A failed SSH read may emit partial output; only a successful snapshot counts.
ready_at=$((SECONDS + 2))
snapshot=$(snapshot_remote_editor_connections /test/project sandbox) || fail 'did not retry snapshot'
[[ "$snapshot" = "$records" ]] || fail 'snapshot included failed-read output'
ready_at=$((SECONDS + 100))
if snapshot=$(snapshot_remote_editor_connections /test/project sandbox 2>/dev/null); then
    fail 'accepted persistent snapshot failure'
fi
[[ -z "$snapshot" ]] || fail 'failed snapshot emitted connection records'
ready_at=0
records=''
if snapshot_remote_editor_connections /test/project sandbox >/dev/null 2>&1; then
    fail 'accepted an empty bootstrap snapshot'
fi
printf 'PASS: editor cleanup and fresh-connection guards\n'
