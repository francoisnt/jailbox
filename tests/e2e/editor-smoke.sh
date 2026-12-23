#!/bin/bash
# Editor smoke test for jailbox.
#
# For each stage: creates a temporary VS Code/VSCodium workspace fixture,
# launches the workspace through jailbox, waits for an editor window to attach
# to the Remote SSH server. Then closes the bootstrap editor, installs the
# proof extension (fixtures/proof-extension/)
# into the remote server, and opens a fresh validation window. It verifies
# the remote extension host activates the extension and executes a shell
# task in the mounted workspace with exit code 0 — i.e. a user opening their
# repo through jailbox gets an operational editor. The task is taken from
# .vscode/tasks.json when the editor discovers it in time, otherwise defined
# via the vscode.tasks API; which path was used is recorded as diagnostics
# and is deliberately not part of the pass/fail gate.
#
# Prerequisites: run tests/integration/wrapper-images.sh first to build the
# jailbox-test-* and jailbox-wrapper-* images.
#
# Cleanup: this run records the exact kind and name of every resource it may
# create in a ledger outside its fixture directories (see
# tests/lib/resource-ledger.sh) and removes only those objects, including after
# an interrupted earlier run. Debris from runs that predate the ledger is never
# discovered; remove it by hand, by exact name.
#
# Usage: tests/e2e/editor-smoke.sh [stage...]
# Env:   JAILBOX_EDITOR_TIMEOUT seconds to wait for a cached editor attach (default: 45)
#        JAILBOX_EDITOR_CACHE_FILL_TIMEOUT seconds for a cold cache fill (default: 300)
#        JAILBOX_EDITOR_COLD_BOOTSTRAP=1 bypasses the shared test cache
#        JAILBOX_KEEP_FAILED=1 keeps failed temp projects/containers for diagnosis
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"
# shellcheck source=tests/lib/logging.sh
source "$JAILBOX_DIR/tests/lib/logging.sh"
if [[ ${BASH_SOURCE[0]} = "$0" ]]; then
    test_log_entrypoint "$SCRIPT_DIR/${BASH_SOURCE[0]##*/}" "$@"
fi

# shellcheck source=src/host/core/project/hash.sh
source "$JAILBOX_DIR/src/host/core/project/hash.sh"
# shellcheck source=tests/lib/run-meta.sh
source "$JAILBOX_DIR/tests/lib/run-meta.sh"
# shellcheck source=tests/lib/resource-ledger.sh
source "$JAILBOX_DIR/tests/lib/resource-ledger.sh"
# shellcheck source=tests/lib/editor/workflows.sh
source "$JAILBOX_DIR/tests/lib/editor/workflows.sh"

ALL_STAGES=(debian alpine fedora egress)
VSCODE_STAGES=(debian fedora egress)
PROOF_FILE=".jailbox-editor-proof"
# Marker/label values must match tests/e2e/fixtures/proof-extension/extension.js.
EXT_ACTIVATION_MARKER=".jailbox-editor-ext-activated"
EXT_TASK_RESULT=".jailbox-editor-task-result"
TASK_LABEL="jailbox: validate remote session"
EDITOR_TIMEOUT="${JAILBOX_EDITOR_TIMEOUT:-45}"
EDITOR_CACHE_FILL_TIMEOUT="${JAILBOX_EDITOR_CACHE_FILL_TIMEOUT:-300}"

PASSED=0
FAILED=0
LOG_DIR=""
RUN_LOG=""
PROOF_VSIX=""
EDITOR_CACHE_ROOT=""
EDITOR_CACHE_BASE=""
EDITOR_CACHE_VERSION=""
EDITOR_CACHE_COMMIT=""
EDITOR_CACHE_ARCH=""
EDITOR_CACHE_SEEDED=0

# ── helpers ───────────────────────────────────────────────────────────────────

die()   { echo "Error: $*" >&2; exit 1; }
pass()  { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail()  { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

jailbox_container_name() {
    jailbox_resource_prefix_for_path "$1"
}

jailbox_home_volume_name() {
    printf '%s-home\n' "$(jailbox_resource_prefix_for_path "$1")"
}

jailbox_ssh_config() {
    local hash

    hash=$(jailbox_project_hash_for_path "$1")
    printf '%s/jailbox/projects/%s/ssh-generation/ssh_config\n' "${XDG_STATE_HOME:-$HOME/.local/state}" "$hash"
}

jailbox_editor_user_data() {
    local project_dir="$1"
    local hash

    hash=$(jailbox_project_hash_for_path "$project_dir")
    printf '%s/jailbox/editor-profiles/%s\n' "${XDG_STATE_HOME:-$HOME/.local/state}" "$hash"
}

stage_test_image() {
    case "$1" in
        egress) echo "jailbox-test-debian" ;;
        *)      echo "jailbox-test-$1" ;;
    esac
}

stage_wrapper_image() {
    case "$1" in
        egress) echo "jailbox-wrapper-debian" ;;
        *) echo "jailbox-wrapper-$1" ;;
    esac
}

usage() {
    cat <<EOF
Usage: $(basename "$0") [stage...]

Launch VSCodium/VS Code through jailbox, verify a Remote SSH probe creates
$PROOF_FILE in a temporary workspace, then verify the remote extension host
activates the jailbox proof extension and executes a shell task in the
mounted workspace with exit code 0. tasks.json discovery is diagnostic-only.

Stages: ${ALL_STAGES[*]}
Default: all stages in order.
VS Code default: ${VSCODE_STAGES[*]} (VS Code Remote SSH does not support Alpine SSH hosts).

Requires: podman, ssh, ssh-keygen, python3, VSCodium or VS Code CLI.
Run tests/integration/wrapper-images.sh first to build the jailbox-test-* and
jailbox-wrapper-* images.

Environment:
  JAILBOX_EDITOR_TIMEOUT  Seconds to wait for editor attach (default: 45)
  JAILBOX_EDITOR_CACHE_FILL_TIMEOUT
                          Seconds to allow the first uncached server install (default: 300)
  JAILBOX_EDITOR_COLD_BOOTSTRAP=1
                          Bypass the shared test cache and exercise remote download
  JAILBOX_EDITOR          Editor CLI to test: codium or code (default: auto)
  JAILBOX_KEEP_FAILED=1   Keep failed temp workspaces/containers for diagnosis

The shared cache is under ${XDG_CACHE_HOME:-$HOME/.cache}/jailbox/editor-server.
Remove that directory to clear it. Old editor versions are pruned automatically.
EOF
}

setup_logging() {
    test_suite_directory "$JAILBOX_DIR" editor editor || return 1
    LOG_DIR=$TEST_SUITE_LOG_DIR
    RUN_LOG="$LOG_DIR/editor-smoke.log"
    mkdir -p "$LOG_DIR"
    write_run_meta "$LOG_DIR"
    run_meta_editor "$LOG_DIR" "$(editor_bin || true)"
}

log_run() {
    printf '%s\n' "$*" | test_timestamp_stream | tee -a "$RUN_LOG"
}

# shellcheck source=tests/lib/stage-pool.sh
source "$JAILBOX_DIR/tests/lib/stage-pool.sh"
STAGE_WORKER_VARIABLES="LOG_DIR RUN_LOG PROOF_VSIX EDITOR_CACHE_ROOT EDITOR_CACHE_BASE EDITOR_CACHE_VERSION EDITOR_CACHE_COMMIT EDITOR_CACHE_ARCH LEDGER_DIR LEDGER_FILE"

run_editor_stage() {
    local stage=$1 logs=$2 index=$3 total=$4 result=0
    PASSED=0
    FAILED=0
    run_stage "$stage" "$index" "$total" || result=1
    test_phase_end "$result" || result=1
    ((result == 0)) || FAILED=$((FAILED + 1))
    printf '%s %s\n' "$PASSED" "$FAILED" > "$logs/$stage.counts" || return 1
    return "$result"
}

editor_bin() {
    case "${JAILBOX_EDITOR:-}" in
        "")
            ;;
        codium|code)
            command -v "$JAILBOX_EDITOR"
            return $?
            ;;
        *)
            return 1
            ;;
    esac

    if command -v codium >/dev/null 2>&1; then
        command -v codium
    elif command -v code >/dev/null 2>&1; then
        command -v code
    else
        return 1
    fi
}

editor_name() {
    local bin

    bin=$(editor_bin) || return 1
    case "$(basename "$bin")" in
        codium) echo "codium" ;;
        code)   echo "code" ;;
        *)      basename "$bin" ;;
    esac
}

editor_server_dirs() {
    case "$(editor_name)" in
        codium)
            printf '%s\n' ".vscodium-server" ".vscode-server"
            ;;
        code)
            printf '%s\n' ".vscode-server" ".vscodium-server"
            ;;
        *)
            printf '%s\n' ".vscode-server" ".vscodium-server"
            ;;
    esac
}

initialize_editor_server_cache() {
    local bin
    local -a version_output

    bin=$(editor_bin) || return 1
    mapfile -t version_output < <("$bin" --version)
    [[ "${#version_output[@]}" -ge 3 ]] || die "cannot determine editor version, commit, and architecture"

    EDITOR_CACHE_VERSION="${version_output[0]}"
    EDITOR_CACHE_COMMIT="${version_output[1]}"
    EDITOR_CACHE_ARCH="${version_output[2]}"
    [[ "$EDITOR_CACHE_VERSION" =~ ^[A-Za-z0-9._-]+$ ]] || die "unsafe editor version: $EDITOR_CACHE_VERSION"
    [[ "$EDITOR_CACHE_COMMIT" =~ ^[A-Za-z0-9._-]+$ ]] || die "unsafe editor commit: $EDITOR_CACHE_COMMIT"
    [[ "$EDITOR_CACHE_ARCH" =~ ^[A-Za-z0-9._-]+$ ]] || die "unsafe editor architecture: $EDITOR_CACHE_ARCH"

    EDITOR_CACHE_BASE="${XDG_CACHE_HOME:-$HOME/.cache}/jailbox/editor-server/$(editor_name)"
    EDITOR_CACHE_ROOT="$EDITOR_CACHE_BASE/${EDITOR_CACHE_VERSION}-${EDITOR_CACHE_COMMIT}"
}

prune_editor_server_cache() {
    local old_dir

    [[ -n "$EDITOR_CACHE_BASE" && -n "$EDITOR_CACHE_ROOT" ]] || return 1
    [[ "$EDITOR_CACHE_ROOT" == "$EDITOR_CACHE_BASE/"* ]] || return 1
    mkdir -p "$EDITOR_CACHE_BASE"

    # The cache is disposable test data. Keep only the installed editor's
    # version so editor upgrades cannot accumulate server archives indefinitely.
    for old_dir in "$EDITOR_CACHE_BASE"/*; do
        [[ -d "$old_dir" && ! -L "$old_dir" ]] || continue
        [[ "$old_dir" != "$EDITOR_CACHE_ROOT" ]] || continue
        rm -rf -- "$old_dir"
    done
}

editor_cache_platform() {
    case "$1" in
        alpine) printf 'alpine\n' ;;
        *) printf 'linux\n' ;;
    esac
}

editor_cache_archive() {
    printf '%s/%s-%s.tar.gz\n' "$EDITOR_CACHE_ROOT" "$(editor_cache_platform "$1")" "$EDITOR_CACHE_ARCH"
}

editor_server_relative_path() {
    case "$(editor_name)" in
        codium) printf '.vscodium-server/bin/%s\n' "$EDITOR_CACHE_COMMIT" ;;
        code) printf '.vscode-server/bin/%s\n' "$EDITOR_CACHE_COMMIT" ;;
        *) return 1 ;;
    esac
}

editor_server_cli_name() {
    case "$(editor_name)" in
        codium) printf 'codium-server\n' ;;
        code) printf 'code-server\n' ;;
        *) return 1 ;;
    esac
}

editor_cache_archive_valid() {
    local archive="$1" cli

    [[ -s "$archive" ]] || return 1
    cli=$(editor_server_cli_name) || return 1
    tar -tzf "$archive" 2>/dev/null |
        awk -v expected="${EDITOR_CACHE_COMMIT}/bin/$cli" '
            $0 == expected { found = 1 }
            END { exit !found }
        '
}

seed_editor_server_cache() {
    local project_dir="$1" stage="$2"
    local archive volume image relative cli helper

    EDITOR_CACHE_SEEDED=0
    [[ "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" != "1" ]] || {
        echo "  Editor server cache bypassed (JAILBOX_EDITOR_COLD_BOOTSTRAP=1)"
        return 0
    }

    archive=$(editor_cache_archive "$stage")
    if ! editor_cache_archive_valid "$archive"; then
        echo "  Editor server cache miss: $(editor_cache_platform "$stage")-$EDITOR_CACHE_ARCH"
        return 0
    fi

    volume=$(jailbox_home_volume_name "$project_dir")
    image=$(stage_wrapper_image "$stage")
    relative=$(editor_server_relative_path)
    cli=$(editor_server_cli_name)
    # Both objects this helper creates are recorded before it creates them, and
    # the extraction container is named so it is one of those exact names: an
    # interrupt anywhere in here leaves nothing the ledger cannot recover, even
    # once the fixture directory is gone. --rm removes the helper on the normal
    # path; the ledger entry covers the interrupted one.
    helper="${volume%-home}-seed"
    ledger_record volume "$volume" || return 1
    ledger_record container "$helper" || return 1

    podman volume create --opt o=uid=0,gid=0 "$volume" >/dev/null || return 1

    if ! podman run --rm -i \
        --name "$helper" \
        --network=none \
        --userns=keep-id \
        --user "$(id -u):$(id -g)" \
        --entrypoint /bin/bash \
        -v "$volume:/home/jailbox" \
        -v "$archive:/seed/server.tar.gz:ro,z" \
        "$image" -s -- "$relative" "$cli" < "$JAILBOX_DIR/tests/lib/editor/seed-cache.sh"; then
        echo "  Warning: could not seed editor server cache; falling back to cold bootstrap" >&2
        podman volume rm -f "$volume" >/dev/null 2>&1 || true
        return 0
    fi

    EDITOR_CACHE_SEEDED=1
    echo "  Editor server cache hit: $(editor_cache_platform "$stage")-$EDITOR_CACHE_ARCH"
}

acquire_editor_cache_lock() {
    local lock_dir="$1" attempts owner stale

    attempts=0
    while ! mkdir "$lock_dir" 2>/dev/null; do
        owner=$(cat "$lock_dir/pid" 2>/dev/null || true)
        stale=""
        if [[ ! "$owner" =~ ^[0-9]+$ ]]; then
            # A newly-created lock may not have its pid file yet. Only reclaim
            # a pid-less lock after its directory has aged beyond that window.
            stale=$(find "$lock_dir" -prune -mmin +1 -print 2>/dev/null || true)
            [[ -n "$stale" ]] || {
                attempts=$((attempts + 1))
                [[ "$attempts" -lt 300 ]] || return 1
                sleep 0.2
                continue
            }
        elif kill -0 "$owner" 2>/dev/null; then
            attempts=$((attempts + 1))
            [[ "$attempts" -lt 300 ]] || return 1
            sleep 0.2
            continue
        fi

        rm -f -- "$lock_dir/pid"
        if rmdir "$lock_dir" 2>/dev/null; then
            continue
        fi
        return 1
    done
    printf '%s\n' "$$" > "$lock_dir/pid"
}

release_editor_cache_lock() {
    local lock_dir="$1"

    rm -f -- "$lock_dir/pid"
    rmdir "$lock_dir" 2>/dev/null || true
}

capture_editor_server_cache() {
    local project_dir="$1" stage="$2" ctr="$3"
    local archive lock_dir tmp_archive relative parent status ssh_cfg

    [[ "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" != "1" ]] || return 0
    [[ "$EDITOR_CACHE_SEEDED" -eq 0 ]] || return 0
    archive=$(editor_cache_archive "$stage")
    editor_cache_archive_valid "$archive" && return 0

    mkdir -p "$(dirname "$archive")"
    lock_dir="${archive}.lock"
    if ! acquire_editor_cache_lock "$lock_dir"; then
        echo "  Warning: timed out waiting for editor server cache lock" >&2
        return 0
    fi

    if editor_cache_archive_valid "$archive"; then
        release_editor_cache_lock "$lock_dir"
        return 0
    fi

    tmp_archive=$(mktemp "$(dirname "$archive")/.server.tar.gz.tmp.XXXXXX")
    relative=$(editor_server_relative_path)
    parent="${relative%/*}"
    ssh_cfg=$(jailbox_ssh_config "$project_dir")
    status=0
    ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
        "test -d '/home/jailbox/$relative' && tar -C '/home/jailbox/$parent' -czf - '$EDITOR_CACHE_COMMIT'" \
        > "$tmp_archive" || status=$?

    if [[ "$status" -eq 0 ]] && editor_cache_archive_valid "$tmp_archive"; then
        chmod 600 "$tmp_archive"
        mv "$tmp_archive" "$archive"
        echo "  Cached editor server: $(editor_cache_platform "$stage")-$EDITOR_CACHE_ARCH"
    else
        echo "  Warning: could not capture editor server cache" >&2
        rm -f "$tmp_archive"
    fi
    release_editor_cache_lock "$lock_dir"
}

default_editor_stages() {
    if [[ "$(editor_name)" == "code" ]]; then
        printf '%s\n' "${VSCODE_STAGES[@]}"
    else
        printf '%s\n' "${ALL_STAGES[@]}"
    fi
}

have_display() {
    [[ "$(uname -s)" == "Darwin" ]] && return 0
    [[ -n "${DISPLAY:-}" || -n "${WAYLAND_DISPLAY:-}" ]]
}

write_fixture() {
    local project_dir="$1"
    local stage="$2"
    local run_id="$3"
    local dev_image

    dev_image=$(stage_test_image "$stage")

    mkdir -p "$project_dir/.vscode"
    cat > "$project_dir/jailbox.conf" <<EOF
DEV_IMAGE=${dev_image}
EDITOR=$(basename "$(editor_bin)")
EOF
    if [[ "$stage" == "egress" ]]; then
        printf 'EGRESS_ALLOW=api.ipify.org\n' >> "$project_dir/jailbox.conf"
    fi

    cat > "$project_dir/README.txt" <<EOF
jailbox editor smoke fixture for $stage
EOF
    printf '%s\n' "$run_id" > "$project_dir/.jailbox-editor-run-id"

    cp "$SCRIPT_DIR/editor-validate.sh" "$project_dir/.vscode/jailbox-validate.sh"
    chmod +x "$project_dir/.vscode/jailbox-validate.sh"

    # Run on folder open and through the proof extension, which records the
    # actual task exit status. Neither path uses a direct SSH probe.
    cat > "$project_dir/.vscode/tasks.json" <<EOF
{
  "version": "2.0.0",
  "tasks": [
    {
      "label": "$TASK_LABEL",
      "type": "shell",
      "command": "bash .vscode/jailbox-validate.sh",
      "options": { "cwd": "\${workspaceFolder}" },
      "group": { "kind": "build", "isDefault": true },
      "runOptions": { "runOn": "folderOpen" },
      "problemMatcher": []
    }
  ]
}
EOF
}

close_editor_workspace() {
    local project_dir="$1"
    local ctr="$2"
    local bin user_data

    bin=$(editor_bin) || return 0
    user_data=$(jailbox_editor_user_data "$project_dir")

    "$bin" --user-data-dir "$user_data" \
        --reuse-window \
        --remote "ssh-remote+$ctr" \
        /home/jailbox/project \
        --command workbench.action.closeWindow >/dev/null 2>&1 || true
}

# Every process of the test editor instance references the profile path
# somewhere in its args, but not always adjacent to --user-data-dir: the
# main process's argv gets reordered by the editor launcher. Match on the
# path itself, restricted to editor binaries, so the main process is
# included — leaving it alive while killing its children makes it show a
# "window terminated unexpectedly" crash dialog.
editor_profile_pids() {
    local user_data="$1"

    ps -eo pid=,args= |
        awk -v user_data="$user_data" -v self="$$" '
            index($0, user_data) && $2 ~ /(codium|code|electron)/ && $1 != self {
                print $1
            }
        '
}

# Last-resort teardown for an editor instance that ignored the graceful
# closeWindow request. Do NOT SIGTERM: Electron treats a signalled renderer as
# a crash and the surviving main process pops a "window terminated
# unexpectedly" dialog. SIGKILL the main process first — it cannot be caught,
# so the process dies before running any crash-report code path — then reap
# whatever children remain.
terminate_editor_profile() {
    local project_dir="$1"
    local user_data pids pid

    user_data=$(jailbox_editor_user_data "$project_dir") || return 1
    pids=$(editor_profile_pids "$user_data") || return 1
    [[ -n "$pids" ]] || return 0

    # ps lists parents before children, so the main process is killed first.
    while read -r pid; do
        [[ -n "$pid" ]] || continue
        kill -9 "$pid" >/dev/null 2>&1 || true
    done <<< "$pids"
}

# Prefer a clean shutdown: closeWindow over the editor's own IPC lets Electron
# tear the window down with no crash dialog and no leftover processes. Poll for
# the instance to actually exit before falling back to a forced kill, so the
# graceful path is the norm rather than a race against a fixed sleep.
cleanup_editor_workspace() {
    local project_dir="$1" ctr="$2" user_data deadline pids

    user_data=$(jailbox_editor_user_data "$project_dir") || return 1
    pids=$(editor_profile_pids "$user_data") || return 1
    [[ -n "$pids" ]] || return 0
    printf '  Closing editor processes: %s\n' "${pids//$'\n'/ }"
    close_editor_workspace "$project_dir" "$ctr" || return 1

    deadline=$((SECONDS + 2))
    while (( SECONDS < deadline )); do
        pids=$(editor_profile_pids "$user_data") || return 1
        if [[ -z "$pids" ]]; then
            echo '  Editor processes exited after close request'
            return 0
        fi
        sleep 0.5
    done

    printf '  Forcing editor shutdown; remaining processes: %s\n' "${pids//$'\n'/ }"
    terminate_editor_profile "$project_dir" || return 1
    deadline=$((SECONDS + 10))
    while (( SECONDS < deadline )); do
        pids=$(editor_profile_pids "$user_data") || return 1
        if [[ -z "$pids" ]]; then
            echo '  Editor processes exited after forced shutdown'
            return 0
        fi
        sleep 0.5
    done
    printf '  Editor shutdown incomplete; remaining processes: %s\n' "${pids//$'\n'/ }" >&2
    return 1
}

remote_editor_connections() {
    local project_dir="$1" ctr="$2" ssh_cfg
    ssh_cfg=$(jailbox_ssh_config "$project_dir")
    # Preserve connection IDs and process IDs. The depth covers current
    # .vscode-server/cli/servers/Stable-*/server/... and data/logs/<session>/...,
    # plus older .*-server/bin/*/*.log layouts.
    # A server boot alone is not evidence that a window attached.
    ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" 'bash -s' < "$JAILBOX_DIR/tests/lib/editor/connections.sh" 2>/dev/null
}

snapshot_remote_editor_connections() {
    local project_dir="$1" ctr="$2" connections deadline=$((SECONDS + 10))
    while (( SECONDS < deadline )); do
        if connections=$(remote_editor_connections "$project_dir" "$ctr") && [[ -n "$connections" ]]; then
            printf '%s\n' "$connections"
            return 0
        fi
        sleep 1
    done
    echo "  Could not snapshot bootstrap editor connections before launch (10s retry window)" >&2
    return 1
}

wait_for_remote_editor_ready() {
    local project_dir="$1" ctr="$2" timeout="${3:-$EDITOR_TIMEOUT}"
    local baseline="${4:-}" connections deadline

    deadline=$((SECONDS + timeout))
    while (( SECONDS < deadline )); do
        if connections=$(remote_editor_connections "$project_dir" "$ctr") &&
            [[ -n "$connections" ]] &&
            grep -Fvx -f <(printf '%s\n' "$baseline") <<< "$connections" >/dev/null; then
            return 0
        fi
        sleep 1
    done

    echo "  No fresh remote editor connection within ${timeout}s" >&2
    return 1
}

build_proof_vsix() {
    local out="$1"
    local src="$SCRIPT_DIR/fixtures/proof-extension"

    python3 "$JAILBOX_DIR/tests/lib/editor/build-proof-vsix.py" "$src" "$out"
}

# Installs the proof extension through the remote server's own CLI so it does
# the extensions.json bookkeeping, instead of us hand-writing internal state.
install_proof_extension() {
    local project_dir="$1"
    local ctr="$2"
    local ssh_cfg

    ssh_cfg=$(jailbox_ssh_config "$project_dir")

    ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
        'cat > /tmp/jailbox-editor-proof.vsix' < "$PROOF_VSIX" || return 1

    ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" 'bash -s' < "$JAILBOX_DIR/tests/lib/editor/install-proof-extension.sh" 2>&1 | sed 's/^/    /'
}

# Open a fresh window after installation so its extension host discovers the
# proof extension at startup, without relying on file watchers or reload IPC.
activate_proof_extension() {
    local project_dir="$1"
    local ctr="$2"
    local bin user_data marker deadline baseline

    bin=$(editor_bin) || return 1
    user_data=$(jailbox_editor_user_data "$project_dir")
    marker="$project_dir/$EXT_ACTIVATION_MARKER"
    baseline=$(snapshot_remote_editor_connections "$project_dir" "$ctr") || return 1
    # The initial-launch wrapper's trust flag does not persist across processes.
    JAILBOX_TEST_EDITOR_REAL="$bin" JAILBOX_TEST_SEED_SETTINGS=0 \
        bash "$JAILBOX_DIR/tests/fixtures/editor-smoke/editor.sh" \
        --user-data-dir "$user_data" --new-window \
        --remote "ssh-remote+$ctr" \
        /home/jailbox/project || return 1
    echo "  Waiting up to ${EDITOR_TIMEOUT}s for the fresh window to attach..."
    wait_for_remote_editor_ready "$project_dir" "$ctr" "$EDITOR_TIMEOUT" "$baseline" || {
        echo "  Fresh editor window did not attach before the deadline" >&2
        return 1
    }
    echo "  Fresh window attached; waiting up to ${EDITOR_TIMEOUT}s for proof extension activation..."
    deadline=$((SECONDS + EDITOR_TIMEOUT))

    while (( SECONDS < deadline )); do
        [[ -f "$marker" ]] && return 0
        sleep 1
    done

    [[ -f "$marker" ]] || {
        echo "  Fresh window attached, but the proof extension did not activate before the deadline" >&2
        return 1
    }
}

wait_for_task_result() {
    local project_dir="$1"
    local result="$project_dir/$EXT_TASK_RESULT"
    local deadline

    # The extension spends up to 45s on tasks.json discovery before falling
    # back to a synthesized task, then runs the task; allow for both.
    deadline=$((SECONDS + EDITOR_TIMEOUT + 60))
    while (( SECONDS < deadline )); do
        [[ -f "$result" ]] && return 0
        sleep 1
    done

    [[ -f "$result" ]]
}

validate_task_result() {
    local project_dir="$1"
    local run_id="$2"
    local result="$project_dir/$EXT_TASK_RESULT"
    local rc=0

    assert_proof_contains "$result" "run_id=$run_id" "task result belongs to this test run" || rc=1
    assert_proof_contains "$result" "task_exit_code=0" "editor executed a shell task in the workspace (exit 0)" || rc=1

    # tasks.json discovery is editor-internal and diagnostic-only: the gate
    # asserts the editor can execute in the repo, not workbench task discovery.
    if ! grep -Fqx "task_source=workspace" "$result"; then
        echo "  note: tasks.json discovery timed out; the task was defined via the API instead"
    fi

    echo "  Task result:"
    sed 's/^/    /' "$result"

    return "$rc"
}

assert_proof_contains() {
    local proof_path="$1"
    local needle="$2"
    local desc="$3"

    if grep -Fqx "$needle" "$proof_path"; then
        pass "$desc"
        return 0
    else
        fail "$desc"
        return 1
    fi
}

validate_proof() {
    local project_dir="$1"
    local stage="$2"
    local run_id="$3"
    local proof_path
    local rc=0

    proof_path="$project_dir/$PROOF_FILE"

    if [[ -f "$proof_path" && ! -L "$proof_path" ]]; then
        pass "proof file exists in temp workspace"
    else
        fail "proof file exists in temp workspace"
        return 1
    fi

    assert_proof_contains "$proof_path" "run_id=$run_id" "proof file belongs to this test run" || rc=1
    assert_proof_contains "$proof_path" "workspace_writable=yes" "remote workspace is writable" || rc=1
    assert_proof_contains "$proof_path" "pwd=/home/jailbox/project" "probe cwd is the mounted remote workspace" || rc=1
    if [[ "$stage" = debian ]]; then
        assert_proof_contains "$proof_path" "hostname=$(hostname)" "editor shell task resolves the forwarded host command" || rc=1
    fi

    if [[ "$stage" == "egress" ]]; then
        assert_proof_contains "$proof_path" "proxy_configured=yes" "editor task inherits SSH proxy configuration" || rc=1
    else
        assert_proof_contains "$proof_path" "proxy_configured=no" "unfiltered editor task has no proxy configuration" || rc=1
    fi

    if [[ "$rc" -ne 0 ]]; then
        echo "  Proof file:"
        sed 's/^/    /' "$proof_path"
    fi

    return "$rc"
}

collect_failure_diagnostics() {
    local stage="$1"
    local project_dir="$2"
    local ctr="$3"
    local proof_path ssh_cfg server_dir find_expr proxy_ctr user_data

    proof_path="$project_dir/$PROOF_FILE"
    ssh_cfg=$(jailbox_ssh_config "$project_dir")
    proxy_ctr="${ctr}-proxy"
    user_data=$(jailbox_editor_user_data "$project_dir")
    find_expr=""
    while read -r server_dir; do
        [[ -n "$server_dir" ]] || continue
        find_expr="${find_expr:+$find_expr -o }-path '/home/jailbox/${server_dir}/*'"
    done < <(editor_server_dirs)

    echo ""
    echo "  Diagnostics for failed stage: $stage"
    echo "  Project dir: $project_dir"
    echo "  Container:   $ctr"
    echo "  SSH config:  $ssh_cfg"
    if [[ -f "$project_dir/.jailbox-editor-run-id" ]]; then
        echo "  Run id:      $(cat "$project_dir/.jailbox-editor-run-id")"
    fi
    echo ""

    if [[ -f "$proof_path" ]]; then
        echo "  Proof file:"
        sed 's/^/    /' "$proof_path"
    else
        echo "  Proof file was not created: $proof_path"
    fi

    echo ""
    echo "  Validation fixture:"
    sed 's/^/    /' "$project_dir/.vscode/jailbox-validate.sh" || true

    echo ""
    echo "  Task fixture:"
    sed 's/^/    /' "$project_dir/.vscode/tasks.json" || true

    local artifact
    for artifact in "$EXT_ACTIVATION_MARKER" "$EXT_TASK_RESULT"; do
        echo ""
        if [[ -f "$project_dir/$artifact" ]]; then
            echo "  Extension artifact $artifact:"
            sed 's/^/    /' "$project_dir/$artifact"
        else
            echo "  Extension artifact $artifact: (missing)"
        fi
    done

    echo ""
    echo "  Captured editor launch logs:"
    if [[ -n ${JAILBOX_TEST_EDITOR_LOG_DIR:-} && -d $JAILBOX_TEST_EDITOR_LOG_DIR ]]; then
        find "$JAILBOX_TEST_EDITOR_LOG_DIR" -maxdepth 6 -type f \
            \( -name '*.log' -o -name '*.txt' \) \
            -print -exec tail -80 {} \; 2>&1 | sed 's/^/    /' || true
    else
        echo '    (missing)'
    fi
    echo ""
    echo "  Host editor profile logs:"
    echo "    Profile: $user_data"
    if [[ -d "$user_data/logs" ]]; then
        find "$user_data/logs" -maxdepth 5 -type f \
            \( -name '*.log' -o -name 'exthost*.txt' -o -name 'remoteagent*.txt' \) \
            -print -exec sh -c 'echo --- "$1"; tail -160 "$1"' sh {} \; \
            2>&1 | sed 's/^/    /' || true
    else
        echo "    (missing: $user_data/logs)"
    fi

    echo ""
    echo "  Host editor profile tree:"
    if [[ -d "$user_data" ]]; then
        find "$user_data" -maxdepth 4 -print | sed -n '1,200p' | sed 's/^/    /' || true
    else
        echo "    (missing: $user_data)"
    fi

    echo ""
    echo "  Host editor processes:"
    ps -eo pid=,ppid=,args= |
        awk '/(^|[ /])(codium|code)( |$)|open-remote-ssh|remote-ssh/ { print }' |
        sed 's/^/    /' || true

    if [[ -f "$ssh_cfg" ]]; then
        echo ""
        echo "  Remote workspace listing:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            'bash -s -- workspace' < "$JAILBOX_DIR/tests/lib/editor/remote-diagnostics.sh" \
            2>&1 | sed 's/^/    /' || true

        echo ""
        echo "  Managed downloader proxy blocks:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            'bash -s -- proxy' < "$JAILBOX_DIR/tests/lib/editor/remote-diagnostics.sh" \
            2>&1 | sed 's/^/    /' || true

        echo ""
        echo "  Remote editor/server processes:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            "ps -o pid,ppid,args -A | grep -E 'codium|code|node|extension|server' | grep -v grep || true" \
            2>&1 | sed 's/^/    /' || true

        echo ""
        echo "  Editor server directories:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            'bash -s -- directories' < "$JAILBOX_DIR/tests/lib/editor/remote-diagnostics.sh" \
            2>&1 | sed 's/^/    /' || true

        echo ""
        echo "  Remote Machine settings:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            'bash -s -- settings' < "$JAILBOX_DIR/tests/lib/editor/remote-diagnostics.sh" \
            2>&1 | sed 's/^/    /' || true

        echo ""
        echo "  VS Code/VSCodium server logs:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            "find /home/jailbox -maxdepth 8 \\( $find_expr \\) -type f \\( -name '*.log' -o -name 'log.txt' \\) -print -exec sh -c 'echo --- \$1; tail -160 \"\$1\"' sh {} \\;" \
            2>&1 | sed 's/^/    /' || true
    fi

    if [[ "$stage" == "egress" ]]; then
        echo ""
        echo "  Egress proxy logs:"
        podman logs "$proxy_ctr" 2>&1 | tail -200 | sed 's/^/    /' || true
    fi
}

cleanup_stage() {
    local project_dir="$1"

    if [[ -n "$project_dir" ]]; then
        if (
            cd "$project_dir"
            "$JAILBOX_DIR/src/jailbox" --clean 2>/dev/null
        ); then
            :
        fi
        rm -rf "$project_dir"
    fi
}

cleanup_successful_stage() {
    cleanup_editor_workspace "$1" "$2" || return 1
    cleanup_stage "$1"
}

cleanup_open_editor_stage() {
    if [[ -n "$project_dir" ]]; then
        if [[ "$editor_opened" -eq 1 ]]; then
            cleanup_editor_workspace "$project_dir" "$ctr" 2>/dev/null || true
        fi
        cleanup_stage "$project_dir" 2>/dev/null || true
        project_dir=""
    fi
}

run_stage() {
    local stage="$1"
    local idx="$2"
    local total="$3"
    local ready_timeout run_id rc

    # Not declared local: the EXIT trap fires after this function returns, at
    # which point local variables are out of scope.
    project_dir=""
    ctr=""
    editor_opened=0
    rc=0

    trap cleanup_open_editor_stage EXIT

    echo ""
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"
    printf "  Stage %d/%d  ·  %s\n" "$idx" "$total" "$stage"
    echo "━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━"

    test_phase_begin fixture || return 1
    project_dir=$(mktemp -d "/tmp/jailbox-editor-$stage.XXXXXX") || return 1
    export JAILBOX_TEST_EDITOR_LOG_DIR="$LOG_DIR/$stage.host-editor"
    # Before anything can create them, and outside the fixture directory.
    ledger_record_project_resources "$project_dir" || die "could not record this stage's resources"
    ctr=$(jailbox_container_name "$project_dir")
    run_id="$(date +%s)-$$-$stage"

    write_fixture "$project_dir" "$stage" "$run_id"
    if [[ "$stage" == egress ]]; then
        if ! occupy_editor_subnet "$project_dir" "$ctr"; then
            fail 'could not establish editor collision-fallback fixture'
            return 1
        fi
    fi

    # The setup case needs a brand-new volume. Other stages still exercise
    # seeding the editor cache into a retained home before launch.
    if [[ "$stage" = debian ]]; then
        EDITOR_CACHE_SEEDED=0
        printf 'HOME_SETUP_SCRIPT=setup-home.sh\nHOST_COMMAND_POLICY=editor-host-policy\n' >> "$project_dir/jailbox.conf" || return 1
        printf '[hostname]\nallow\n' > "$project_dir/editor-host-policy" || return 1
        chmod 644 "$project_dir/editor-host-policy" || return 1
        printf '#!/bin/sh\nexit 37\n' > "$project_dir/setup-home.sh" || return 1
        chmod 755 "$project_dir/setup-home.sh" || return 1
    elif ! seed_editor_server_cache "$project_dir" "$stage"; then
        fail "editor server cache prepared"
        cleanup_stage "$project_dir"
        project_dir=""
        return 1
    fi

    test_phase_begin launch || return 1
    if (
        cd "$project_dir"
        # The wrapper seeds remote preferences after frontend up. Its public
        # exec must agree with the policy composed from the minimal fixture.
        editor_stage_machine_policy "$stage" || exit $?
        # shellcheck disable=SC2031 # This launch initializes its own child environment.
        export JAILBOX_TEST_EDITOR_REAL JAILBOX_TEST_CLI="$JAILBOX_DIR/src/jailbox"
        JAILBOX_TEST_EDITOR_REAL=$(editor_bin) || exit $?
        mkdir -p "$project_dir/.vscode/test-editor-bin" || exit $?
        cp "$JAILBOX_DIR/tests/fixtures/editor-smoke/editor.sh" \
            "$project_dir/.vscode/test-editor-bin/${JAILBOX_TEST_EDITOR_REAL##*/}" || exit $?
        chmod 755 "$project_dir/.vscode/test-editor-bin/${JAILBOX_TEST_EDITOR_REAL##*/}" || exit $?
        export PATH="$project_dir/.vscode/test-editor-bin:$PATH"
        if [[ "$stage" = debian ]]; then
            local failure="$LOG_DIR/$stage.setup-failure" setup_status=0
            export JAILBOX_TEST_EDITOR_ATTEMPT_FILE="$LOG_DIR/$stage.editor-attempt"
            export JAILBOX_TEST_REQUIRE_HOME_SETUP=1
            # The negative setup case uses the default ephemeral home.
            (unset JAILBOX_CONFIG_EPHEMERAL_HOME; "$JAILBOX_DIR/src/jailbox" <<< yes) > "$failure" 2>&1 || setup_status=$?
            if [[ "$setup_status" = 0 || -e "$JAILBOX_TEST_EDITOR_ATTEMPT_FILE" ]] ||
                ! grep -Fq 'HOME_SETUP_SCRIPT failed (exit 37)' "$failure"; then
                cat "$failure" >&2
                exit 1
            fi
            # Keep the successful home for subsequent editor tests in this stage.
            printf 'EPHEMERAL_HOME=false\n' >> jailbox.conf || exit $?
            # shellcheck disable=SC2016 # Expanded by the sandbox setup script.
            printf '%s\n' '#!/bin/sh' 'touch "$HOME/.jailbox-test-home-setup"' > setup-home.sh || exit $?
        fi
        "$JAILBOX_DIR/src/jailbox"
    ) 2>&1; then
        pass "jailbox launched editor workspace"
        editor_opened=1
    else
        fail "jailbox launched editor workspace"
        rc=1
    fi

    if [[ "$rc" -eq 0 ]]; then
        test_phase_begin bootstrap || return 1
        ready_timeout="$EDITOR_TIMEOUT"
        if [[ "$EDITOR_CACHE_SEEDED" -eq 0 ]]; then
            ready_timeout="$EDITOR_CACHE_FILL_TIMEOUT"
        fi
        echo "  Waiting up to ${ready_timeout}s for an editor window to attach to the remote..."
        if wait_for_remote_editor_ready "$project_dir" "$ctr" "$ready_timeout"; then
            pass "editor window attached to remote (extension host launched)"
            capture_editor_server_cache "$project_dir" "$stage" "$ctr"
        else
            fail "editor window attached to remote (extension host launched)"
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 ]]; then
        test_phase_begin proof-extension || return 1
        echo "  Closing bootstrap editor before installing the proof extension..."
        cleanup_editor_workspace "$project_dir" "$ctr" || {
            fail "bootstrap editor shutdown"
            collect_failure_diagnostics "$stage" "$project_dir" "$ctr"
            return 1
        }
        echo "  Installing proof extension into remote editor server..."
        if install_proof_extension "$project_dir" "$ctr"; then
            pass "proof extension installed in remote editor server"
        else
            fail "proof extension installed in remote editor server"
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 ]]; then
        test_phase_begin validation || return 1
        echo "  Opening a fresh validation window..."
        if activate_proof_extension "$project_dir" "$ctr"; then
            pass "proof extension activated in remote extension host"
        else
            fail "proof extension activated in remote extension host"
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 ]]; then
        echo "  Waiting up to $((EDITOR_TIMEOUT + 60))s for extension-run task result..."
        if wait_for_task_result "$project_dir"; then
            pass "extension reported a task result"
        else
            fail "extension reported a task result"
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 ]]; then
        validate_task_result "$project_dir" "$run_id" || rc=1
        validate_proof "$project_dir" "$stage" "$run_id" || rc=1
        if verify_editor_settings "$project_dir" "$stage"; then
            pass 'real editor applies isolated settings at the reported endpoint'
        else
            fail 'real editor applies isolated settings at the reported endpoint'
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 ]]; then
        test_phase_begin workflows || return 1
        if ! verify_editor_workflows "$project_dir" "$stage" "$ctr"; then
            fail 'public frontend reopen, resume, and policy switches'
            rc=1
        fi
    fi

    if [[ "$rc" -eq 0 && "$stage" = debian ]]; then
        test_phase_begin git-relay || return 1
        # The previous reopen refreshed the run ID in the fixture.
        run_id=$(cat "$project_dir/.jailbox-editor-run-id") || return 1
        [[ -n "$run_id" ]] || return 1
        if verify_editor_git_relay "$project_dir" "$ctr" "$run_id"; then
            pass 'built-in editor Git integration publishes, fetches and reports relay refusals'
        else
            fail 'built-in editor Git integration with the relay'
            rc=1
        fi
    fi

    if [[ "$rc" -ne 0 ]]; then
        collect_failure_diagnostics "$stage" "$project_dir" "$ctr"
        if [[ "$editor_opened" -eq 1 ]]; then
            cleanup_editor_workspace "$project_dir" "$ctr"
        fi
        if [[ "${JAILBOX_KEEP_FAILED:-}" == "1" ]]; then
            echo ""
            echo "  Keeping failed workspace and container because JAILBOX_KEEP_FAILED=1"
            echo "  Workspace: $project_dir"
            return 1
        fi
    fi

    test_phase_end "$rc" || return 1
    test_phase_begin cleanup || return 1
    # Keep teardown inside the worker's resource allowance.
    if [[ "$rc" -eq 0 ]]; then
        if [[ "$editor_opened" -eq 1 ]]; then
            cleanup_successful_stage "$project_dir" "$ctr" || {
                fail "editor stage cleanup"
                collect_failure_diagnostics "$stage" "$project_dir" "$ctr"
                return 1
            }
        else
            cleanup_stage "$project_dir" || return 1
        fi
        project_dir=""
        return 0
    fi

    if [[ "$editor_opened" -eq 1 ]]; then
        cleanup_editor_workspace "$project_dir" "$ctr"
    fi
    cleanup_stage "$project_dir"
    project_dir=""  # disarm the EXIT trap — cleanup already done
    return "$rc"
}

# ── main ──────────────────────────────────────────────────────────────────────

# The coordinator joins workers before releasing anything they may still use.
cleanup_editor_pool() {
    local status=$?
    trap - EXIT
    trap '' INT TERM HUP
    stage_pool_cancel || { ((status != 0)) || status=1; }
    test_progress_complete
    exit "$status"
}

main() {
    trap cleanup_editor_pool EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'exit 129' HUP
    if [[ "${1:-}" == "--help" || "${1:-}" == "-h" ]]; then
        usage
        exit 0
    fi

    command -v podman     >/dev/null 2>&1 || die "podman is required"
    command -v ssh        >/dev/null 2>&1 || die "ssh is required"
    command -v ssh-keygen >/dev/null 2>&1 || die "ssh-keygen is required"
    command -v python3    >/dev/null 2>&1 || die "python3 is required (packages the proof extension vsix)"
    editor_bin >/dev/null || die "neither 'codium' nor 'code' was found in PATH"
    have_display || die "no graphical display session found; run tests/run runtime on headless hosts"
    [[ "$EDITOR_TIMEOUT" =~ ^[0-9]+$ ]] || die "JAILBOX_EDITOR_TIMEOUT must be a positive integer"
    [[ "$EDITOR_TIMEOUT" -gt 0 ]] || die "JAILBOX_EDITOR_TIMEOUT must be greater than zero"
    [[ "$EDITOR_CACHE_FILL_TIMEOUT" =~ ^[0-9]+$ ]] || die "JAILBOX_EDITOR_CACHE_FILL_TIMEOUT must be a positive integer"
    [[ "$EDITOR_CACHE_FILL_TIMEOUT" -gt 0 ]] || die "JAILBOX_EDITOR_CACHE_FILL_TIMEOUT must be greater than zero"
    case "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" in
        ""|0|1) ;;
        *) die "JAILBOX_EDITOR_COLD_BOOTSTRAP must be 0 or 1" ;;
    esac
    local stages=("$@")
    if [[ -z "${stages[*]-}" ]]; then
        stages=()
        while IFS= read -r stage; do
            stages+=("$stage")
        done < <(default_editor_stages)
    fi

    for s in "${stages[@]}"; do
        local valid=0
        for a in "${ALL_STAGES[@]}"; do
            [[ "$s" == "$a" ]] && valid=1 && break
        done
        [[ "$valid" -eq 1 ]] || die "unknown stage '$s'. Valid: ${ALL_STAGES[*]}"
        if [[ "$(editor_name)" == "code" && "$s" == "alpine" ]]; then
            die "VS Code Remote SSH does not support Alpine SSH hosts; use codium to test the alpine stage"
        fi
    done

    local required_image wrapper_image
    for stage in "${stages[@]}"; do
        required_image=$(stage_test_image "$stage")
        podman image exists "$required_image" 2>/dev/null || \
            die "$required_image not found - run tests/integration/wrapper-images.sh first"
        if [[ "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" != "1" ]]; then
            wrapper_image=$(stage_wrapper_image "$stage")
            podman image exists "$wrapper_image" 2>/dev/null || \
                die "$wrapper_image not found - run tests/integration/wrapper-images.sh first"
        fi
    done

    if [[ "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" != "1" ]]; then
        command -v tar >/dev/null 2>&1 || die "tar is required for editor server caching"
        initialize_editor_server_cache
        prune_editor_server_cache || die "could not initialize the editor server cache"
    fi

    ledger_begin_run editor || die "could not initialize the test resource ledger"
    ledger_prune_stale_runs
    setup_logging

    PROOF_VSIX="$LOG_DIR/jailbox-editor-proof.vsix"
    build_proof_vsix "$PROOF_VSIX" || die "failed to package the proof extension vsix"

    log_run "jailbox editor smoke test"
    log_run "Stages : ${stages[*]}"
    log_run "Timeout: cached attach ${EDITOR_TIMEOUT}s; cold cache fill ${EDITOR_CACHE_FILL_TIMEOUT}s"
    log_run "Editor : $(editor_name)"
    if [[ "${JAILBOX_EDITOR_COLD_BOOTSTRAP:-}" == "1" ]]; then
        log_run "Cache  : bypassed (cold bootstrap)"
    else
        log_run "Cache  : $EDITOR_CACHE_ROOT"
    fi
    log_run "Logs   : $LOG_DIR"
    log_run ""
    log_run "This test opens isolated editor windows and automates validation after launch."
    log_run ""

    local pool_result=0
    run_stage_pool editor "${JAILBOX_TEST_GATE:-editor}" "$LOG_DIR" run_editor_stage "${BASH_SOURCE[0]}" "${stages[@]}" || pool_result=1
    PASSED=$((PASSED + STAGE_PASSED))
    FAILED=$((FAILED + STAGE_FAILED))

    # Every teardown has finished, so anything still standing under a recorded
    # name is this run's leftover. Whatever survives here stays in the ledger
    # for the next run to retry. JAILBOX_KEEP_FAILED asks for exactly those
    # leftovers, so the sweep is skipped and the ledger is left for the next
    # run — which will announce each object before removing it.
    if [[ "${JAILBOX_KEEP_FAILED:-}" == "1" ]]; then
        echo ""
        echo "Leaving this run's resources in place because JAILBOX_KEEP_FAILED=1"
        echo "The next editor-smoke run removes them; the ledger is $LEDGER_FILE"
    else
        ledger_sweep_own_run
    fi

    log_run ""
    log_run "──────────────────────────────────────────────────────────────────────"
    log_run "Results: $PASSED passed, $FAILED failed"
    if [[ -n "${STAGE_FAILED_STAGES[*]-}" ]]; then
        log_run "Failed stages: ${STAGE_FAILED_STAGES[*]}"
    fi
    log_run "Full logs: $(run_log_path "$LOG_DIR")"

    [[ "$FAILED" -eq 0 && "$pool_result" -eq 0 ]]
}

if [[ ${BASH_SOURCE[0]} = "$0" ]]; then main "$@"; fi
