#!/bin/bash
# E2E test for jailbox.
#
# For each stage: runs the full jailbox CLI, then while the container is still
# up runs headless SSH assertions covering tools, shell, mounts, and egress.
# Stages run with resource-based concurrency limits and separate saved logs.
#
# Prerequisites: run tests/integration/wrapper-images.sh first to build the jailbox-test-* images.
#
# Cleanup: this run records the exact kind and name of every resource it may
# create in a ledger outside its fixture directories (see
# tests/lib/resource-ledger.sh) and removes only those objects, including after
# an interrupted earlier run. Debris from runs that predate the ledger is never
# discovered; remove it by hand, by exact name.
#
# Usage: tests/e2e/headless.sh [stage...]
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
# shellcheck source=tests/lib/fixture-ports.sh
source "$JAILBOX_DIR/tests/lib/fixture-ports.sh"
# shellcheck source=tests/lib/headless-policy.sh
source "$JAILBOX_DIR/tests/lib/headless-policy.sh"

ALL_STAGES=(debian alpine fedora egress)

PASSED=0
FAILED=0
stub_dir=""

# ── helpers ───────────────────────────────────────────────────────────────────

die()   { echo "Error: $*" >&2; exit 1; }
pass()  { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail()  { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

jailbox_container_name() {
    jailbox_resource_prefix_for_path "$1"
}

jailbox_ssh_config() {
    local hash

    hash=$(jailbox_project_hash_for_path "$1")
    printf '%s/jailbox/projects/%s/ssh-generation/ssh_config\n' "${XDG_STATE_HOME:-$HOME/.local/state}" "$hash"
}

usage() {
    cat <<EOF
Usage: $(basename "$0") [stage...]

End-to-end jailbox tests. Runs the full CLI pipeline then verifies
tools, shell, mounts, and egress via SSH.

Run tests/integration/wrapper-images.sh first to build the jailbox-test-* images.

Stages: ${ALL_STAGES[*]}

Requires: podman, ssh, ssh-keygen, curl

EOF
}

# ── SSH assertion helpers ─────────────────────────────────────────────────────

e2e_ssh() {
    local config="$1" ctr="$2"; shift 2
    ssh -F "$config" -o ConnectTimeout=3 "$ctr" "$@" 2>/dev/null
}

assert_ssh() {
    local config="$1" ctr="$2" desc="$3"; shift 3
    if e2e_ssh "$config" "$ctr" "$@"; then
        pass "$desc"
    else
        fail "$desc"
    fi
}

assert_ssh_fails() {
    local config="$1" ctr="$2" desc="$3"; shift 3
    if e2e_ssh "$config" "$ctr" "$@"; then
        fail "$desc (expected failure, got success)"
    else
        pass "$desc"
    fi
}

assert_eq() {
    local desc="$1" expected="$2" actual="$3"
    if [[ "$actual" == "$expected" ]]; then
        pass "$desc"
    else
        fail "$desc (expected '$expected', got '$actual')"
    fi
}

stage_forward_port() {
    case "$1" in
        debian)       echo 24229 ;;
        alpine)       echo 24230 ;;
        fedora)       echo 24231 ;;
        egress)             echo 24234 ;;
        *) die "unknown stage: $1" ;;
    esac
}

stage_test_image() {
    case "$1" in
        egress) echo "jailbox-test-debian" ;;
        *)      echo "jailbox-test-$1" ;;
    esac
}

assert_local_forwarding() {
    local config="$1" ctr="$2" port="$3" desc="$4"
    local forward_pid=""

    ssh -F "$config" -N -L "127.0.0.1:${port}:127.0.0.1:2222" "$ctr" >/dev/null 2>&1 &
    forward_pid=$!

    for _ in $(seq 1 20); do
        if timeout 1 bash -c \
            "exec 3<>/dev/tcp/127.0.0.1/$port; IFS= read -r line <&3; [[ \$line == SSH-* ]]" \
            2>/dev/null; then
            kill "$forward_pid" >/dev/null 2>&1 || true
            wait "$forward_pid" 2>/dev/null || true
            pass "$desc"
            return 0
        fi
        sleep 0.1
    done

    kill "$forward_pid" >/dev/null 2>&1 || true
    wait "$forward_pid" 2>/dev/null || true
    echo "  Forwarding diagnostic:"
    ssh -vv -F "$config" -o ConnectTimeout=3 -N \
        -L "127.0.0.1:${port}:127.0.0.1:2222" "$ctr" 2>&1 \
        | sed 's/^/    /' &
    forward_pid=$!
    sleep 1
    kill "$forward_pid" >/dev/null 2>&1 || true
    wait "$forward_pid" 2>/dev/null || true
    fail "$desc"
}

# Host forwarding needs remote Unix-socket forwards, which OpenSSH only allows
# with AllowTcpForwarding yes. PermitListen none must still refuse remote TCP
# listeners inside the container. Require the forwarding refusal itself, so a
# connection failure cannot pass as a refusal.
assert_remote_tcp_forwarding_refused() {
    local config="$1" ctr="$2" port="$3" desc="$4" output

    if output=$(timeout 15 ssh -F "$config" -T -o ExitOnForwardFailure=yes \
        -R "127.0.0.1:${port}:127.0.0.1:2222" "$ctr" true 2>&1); then
        fail "$desc"
        return 0
    fi
    if [[ $output == *"remote port forwarding failed"* ]]; then
        pass "$desc"
    else
        echo "  Remote forwarding diagnostic:"
        printf '    %s\n' "${output//$'\n'/$'\n'    }"
        fail "$desc"
    fi
}

# ── stub VS Code ──────────────────────────────────────────────────────────────
# Minimal stub: answer extension inventory and validate launch arguments/settings.
# The real SSH assertions run after jailbox exits, while the container is up.

setup_stub_editor() {
    cp "$JAILBOX_DIR/tests/fixtures/headless-editor.sh" "$stub_dir/code"
    chmod +x "$stub_dir/code"
    ln -sf "$stub_dir/code" "$stub_dir/codium"
}

# ── run_e2e_case ──────────────────────────────────────────────────────────────
# Designed to run inside a subshell. PASSED/FAILED are subshell-local.

cleanup_e2e_stage() {
    local status=$?
    test_phase_end "$status" || true
    test_phase_begin cleanup || true
    echo "$PASSED $FAILED" > "$stage_counts_file"
    if [[ -n "$project_dir" ]]; then
        (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" --clean 2>/dev/null || true)
        rm -rf "$project_dir"
    fi
    test_phase_end "$status" || true
}

run_e2e_case() {
    local stage="$1"
    local log_dir="$2"
    local status_artifact_dir="$log_dir/$stage.status" status_observation=0
    mkdir -p "$status_artifact_dir" || { fail 'could not create status artifact directory'; return 1; }

    # Not declared local: EXIT trap fires after the function returns, at which
    # point local variables are out of scope.
    project_dir=""

    stage_counts_file="$log_dir/$stage.counts"
    trap cleanup_e2e_stage EXIT

    echo ""
    echo "── e2e: $stage (user: jailbox) ─────────────────────────────────────"

    test_phase_begin fixture || return 1
    project_dir=$(test_fixture_project "/tmp/jailbox-e2e-$stage" "$stub_dir/ports" test_fixture_port_available) || return 1
    # Before anything can create them, and outside the fixture directory.
    ledger_record_project_resources "$project_dir" || return 1
    git -C "$project_dir" init -q
    printf 'initial\n' > "$project_dir/README.txt"
    git -C "$project_dir" add README.txt
    git -C "$project_dir" \
        -c user.name=jailbox-e2e \
        -c user.email=jailbox-e2e@example.invalid \
        commit -q -m "initial"

    local dev_image
    dev_image=$(stage_test_image "$stage")
    if [[ "$stage" = debian ]]; then
        assert_isolated_status_inventory "$project_dir" "$dev_image" || {
            fail 'isolated status inventory fixtures failed'; return 1;
        }
    fi

    mkdir -p "$project_dir/config"
    mkdir -p "$project_dir/protected-policy" "$project_dir/linked-policy"
    printf 'protected target\n' > "$project_dir/linked-policy/file"
    ln -s ../linked-policy "$project_dir/protected-policy/target"
    cat > "$project_dir/config/runtime.conf" << EOF
DEV_IMAGE=${dev_image}
EOF
    if [[ "$stage" = debian ]]; then
        # Reuse the existing stop/relaunch cycle to test changed build inputs.
        printf 'FROM %s\nCOPY rebuild-payload /rebuild-payload\n' "$dev_image" > "$project_dir/Containerfile"
        printf 'initial\n' > "$project_dir/rebuild-payload"
        printf 'DEV_CONTAINERFILE=Containerfile\n' > "$project_dir/config/runtime.conf"
    fi
    if [[ "$stage" == "egress" ]]; then
        printf 'EGRESS_ALLOW=api.ipify.org\n' >> "$project_dir/config/runtime.conf"
    fi
    # Explicit anchors let machine attachments reproduce this file-driven
    # fixture's complete mount inventory with identical environment policy.
    printf 'GIT_RELAY=off\nREADONLY_PATHS=protected-policy\nPROTECTION_ANCHORS=jailbox.conf,config/runtime.conf\n' >> "$project_dir/config/runtime.conf"

    # Launch requires the default policy anchor even when it selects another
    # config. Create it with the real command so this gate covers the
    # init -> launch flow rather than a hand-written fixture file.
    if (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" init) >/dev/null; then
        pass "init creates the default policy anchor"
    else
        fail "init could not create the default policy anchor"
        return 1
    fi

    # The general headless contract exercises a direct project mount,
    # including raw container resumes. The dedicated relay phase opts in.
    export JAILBOX_E2E_PROJECT="$project_dir" JAILBOX_CONFIG_GIT_RELAY=off

    test_phase_begin initial-launch || return 1
    # ── Phase 1: full jailbox pipeline ────────────────────────────────────────
    if (
        cd "$project_dir"
        JAILBOX_E2E_REJECT_EDITOR=1 PATH="$stub_dir:$PATH" \
            "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf --no-editor
    ) 2>&1; then
        pass "up pipeline (build → start → SSH wait → validation)"
    else
        fail "pipeline failed"
        return 1
    fi

    test_phase_begin attachment-checks || return 1
    # ── Phase 2: headless assertions (container still running) ────────────────
    local ssh_cfg
    ssh_cfg=$(jailbox_ssh_config "$project_dir")
    local ctr
    ctr=$(jailbox_container_name "$project_dir")
    assert_status "$project_dir" running
    local forward_port
    forward_port=$(stage_forward_port "$stage")

    # Shell and tools
    assert_ssh "$ssh_cfg" "$ctr" "login shell is executable" \
        "shell=\$(grep -m1 '^jailbox:' /etc/passwd | cut -d: -f7); test -x \"\$shell\""
    assert_ssh "$ssh_cfg" "$ctr" "bash available" "command -v bash >/dev/null"
    assert_ssh "$ssh_cfg" "$ctr" "git available"  "git --version >/dev/null"
    if (
        export JAILBOX_CONFIG_DEV_IMAGE="$dev_image"
        headless_attachment_policy
        if [[ "$stage" = debian ]]; then
            unset JAILBOX_CONFIG_DEV_IMAGE
            export JAILBOX_CONFIG_DEV_CONTAINERFILE=Containerfile
        elif [[ "$stage" = egress ]]; then
            export JAILBOX_CONFIG_EGRESS_ALLOW_0=api.ipify.org
        fi
        bash "$JAILBOX_DIR/tests/lib/shell-runtime.sh" "$JAILBOX_DIR" "$project_dir" "$ctr" "$log_dir/$stage.shell"
    ); then
        pass 'public shell terminal and login behavior'
    else
        fail 'public shell terminal and login behavior'
    fi
    assert_local_forwarding "$ssh_cfg" "$ctr" "$forward_port" "SSH local forwarding works"
    assert_remote_tcp_forwarding_refused "$ssh_cfg" "$ctr" "$forward_port" \
        "SSH refuses remote TCP listeners in the container"

    # Mounts
    assert_ssh "$ssh_cfg" "$ctr" "home writable" "test -w \"\$HOME\""
    assert_ssh "$ssh_cfg" "$ctr" "editor-style project write works with managed UID" \
        "printf '%s\n' edited > /home/jailbox/project/editor-write.txt"
    assert_ssh "$ssh_cfg" "$ctr" "git index write works with managed UID" \
        "git -C /home/jailbox/project add editor-write.txt"
    assert_ssh "$ssh_cfg" "$ctr" 'contained symlink retains writable destination policy' \
        "printf changed > /home/jailbox/project/protected-policy/target/file && test \"\$(cat /home/jailbox/project/linked-policy/file)\" = changed && ! rm /home/jailbox/project/protected-policy/target 2>/dev/null"
    assert_eq 'linked destination follows project base policy' 'changed' "$(cat "$project_dir/linked-policy/file")"
    assert_ssh "$ssh_cfg" "$ctr" "selected in-project config is immutable" \
        "! printf 'DEV_IMAGE=attacker\\n' >> /home/jailbox/project/config/runtime.conf 2>/dev/null && ! rm /home/jailbox/project/config/runtime.conf 2>/dev/null"
    # The anchor is not the selected config for this run; it must still be
    # read-only so the sandbox cannot author policy for a later bare launch.
    assert_ssh "$ssh_cfg" "$ctr" "default config anchor is immutable under external selection" \
        "! printf 'READONLY_PATHS=attacker\\n' >> /home/jailbox/project/jailbox.conf 2>/dev/null && ! rm /home/jailbox/project/jailbox.conf 2>/dev/null"
    if [[ "$stage" != "egress" ]]; then
        assert_ssh "$ssh_cfg" "$ctr" "no stale managed downloader proxy blocks" \
            'bash -s -- absent' < "$JAILBOX_DIR/tests/lib/sandbox/check-managed-proxy.sh"
    fi

    # Command mode must not create host-side editor settings.
    local settings_hash settings_path
    settings_hash=$(jailbox_project_hash_for_path "$project_dir")
    settings_path="${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/editor-profiles/$settings_hash/User/settings.json"
    if [[ ! -e "$settings_path" ]]; then
        pass "up creates no editor settings"
    else
        fail "up creates no editor settings"
    fi

    test_phase_begin network-checks || return 1
    # Egress policy (only run for the egress stage)
    if [[ "$stage" == "egress" ]]; then
        local proxy_ctr="${ctr}-proxy" proxy_url state_hash filter_path

        proxy_url=$(grep -Eo 'HTTPS_PROXY=[^ ]+' "$ssh_cfg" | head -1 | cut -d= -f2-)
        state_hash=$(jailbox_project_hash_for_path "$project_dir")
        filter_path="${XDG_STATE_HOME:-$HOME/.local/state}/jailbox/projects/$state_hash/tinyproxy-filter"

        assert_ssh "$ssh_cfg" "$ctr" "HTTPS_PROXY is set in SSH session" \
            "[ -n \"\$HTTPS_PROXY\" ]"
        # Model editor SSH libraries that do not forward client SetEnv. Keep
        # the generated identity and strict host pinning in this test copy.
        local server_env_config="$log_dir/$stage.server-env.ssh-config"
        sed '/^[[:space:]]*SetEnv[[:space:]]/d' "$ssh_cfg" > "$server_env_config" || return 1
        assert_ssh "$server_env_config" "$ctr" "server supplies all proxy variables without client SetEnv" \
            "bash -s -- $(printf '%q' "$proxy_url")" < "$JAILBOX_DIR/tests/lib/sandbox/check-proxy-environment.sh"
        assert_ssh "$ssh_cfg" "$ctr" "curl downloader proxy block is managed" \
            "bash -s -- curl $(printf '%q' "$proxy_url")" < "$JAILBOX_DIR/tests/lib/sandbox/check-managed-proxy.sh"
        assert_ssh "$ssh_cfg" "$ctr" "wget downloader proxy block is managed" \
            "bash -s -- wget $(printf '%q' "$proxy_url")" < "$JAILBOX_DIR/tests/lib/sandbox/check-managed-proxy.sh"
        if [[ "$proxy_url" =~ ^http://[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+:8888$ ]] &&
            grep -Fq "HTTPS_PROXY=$proxy_url" "$ssh_cfg"; then
            pass "generated SSH config carries proxy environment"
        else
            fail "generated SSH config carries proxy environment"
        fi
        assert_ssh_fails "$ssh_cfg" "$ctr" "DNS resolution is disabled on egress network when getent is available" \
            "command -v getent >/dev/null 2>&1 && getent hosts api.ipify.org"
        if [[ -f "$filter_path" ]] &&
            grep -Fxq '^api\.ipify\.org$' "$filter_path" &&
            ! grep -Fxq '^github\.com$' "$filter_path" &&
            ! grep -Fxq '^githubusercontent\.com$' "$filter_path"; then
            pass "up filter contains configured hosts without editor bootstrap hosts"
        else
            fail "up filter contains configured hosts without editor bootstrap hosts"
        fi
        assert_ssh_fails "$ssh_cfg" "$ctr" "direct HTTP(S) bypassing proxy is blocked" \
            "curl --noproxy '*' --connect-timeout 5 --max-time 5 -fs https://example.com"
        assert_ssh_fails "$ssh_cfg" "$ctr" "raw TCP to external IP is blocked" \
            "timeout 5 bash -c 'exec 3<>/dev/tcp/8.8.8.8/443' 2>/dev/null"
        assert_ssh "$ssh_cfg" "$ctr" "curl via proxy to allowed host (api.ipify.org) succeeds" \
            "curl -fsS --connect-timeout 5 --max-time 10 https://api.ipify.org >/dev/null"
        assert_ssh "$ssh_cfg" "$ctr" "wget via managed proxy config to allowed host succeeds when available" \
            "if command -v wget >/dev/null 2>&1; then wget -qO- --timeout=10 https://api.ipify.org >/dev/null; fi"
        assert_ssh_fails "$ssh_cfg" "$ctr" "curl via proxy to disallowed host fails" \
            "curl --connect-timeout 10 --max-time 10 -fs http://not-in-allowlist.example.org"
        assert_ssh_fails "$ssh_cfg" "$ctr" "proxy rejects CONNECT to non-443 port" \
            "curl --connect-timeout 5 --max-time 5 -fs https://api.ipify.org:8080/"

        # ── Proxy network diagnostics ─────────────────────────────────────────
        echo "  [diag] proxy env vars in SSH session:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            "env | grep -i proxy || echo '(none)'" 2>/dev/null || true
        echo "  [diag] SetEnv lines in generated SSH config:"
        grep -i setenv "$ssh_cfg" 2>/dev/null || echo "(none)"
        echo "  [diag] managed downloader proxy blocks:"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            'bash -s -- proxy' < "$JAILBOX_DIR/tests/lib/editor/remote-diagnostics.sh" \
            2>/dev/null || true
        echo "  [diag] tinyproxy filter:"
        sed 's/^/    /' "$filter_path" 2>/dev/null || echo "    (missing)"
        echo "  [diag] proxy direct reach (wget api.ipify.org, bypassing tinyproxy):"
        podman exec "$proxy_ctr" wget -qO- --timeout=5 http://api.ipify.org 2>&1 || echo "(wget failed)"
        echo "  [diag] curl verbose via proxy (inside jailbox):"
        ssh -F "$ssh_cfg" -o ConnectTimeout=3 "$ctr" \
            "curl -v --connect-timeout 5 --max-time 10 https://api.ipify.org" 2>&1 || true
        echo "  [diag] tinyproxy logs:"
        podman logs "$proxy_ctr" 2>&1 || true
    fi

    test_phase_begin convergence || return 1
    # ── Phase 3: convergence and explicit stop boundary ────────────────────
    local relaunch_output volume_name generation_dir container_id generation_before
    volume_name="${ctr}-home"
    generation_dir=$(dirname "$ssh_cfg")
    container_id=$(podman container inspect "$ctr" --format "{{.Id}}")
    generation_before=$(find "$generation_dir" -type f -exec cksum {} + | sort)
    # shellcheck disable=SC2016
    assert_ssh "$ssh_cfg" "$ctr" "write home content before reuse" 'printf retained > "$HOME/retention-marker"'
    if [[ "$stage" = debian ]]; then
        local previous_managed_id
        previous_managed_id=$(e2e_ssh "$ssh_cfg" "$ctr" id -u) || return 1
        printf 'RUN useradd -m -u %s imageuser\n' "$previous_managed_id" >> "$project_dir/Containerfile"
        printf 'ENV REBUILD_TEST=changed\n'  >> "$project_dir/Containerfile"
        printf 'changed\n' > "$project_dir/rebuild-payload"
    fi
    if relaunch_output=$( (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf --no-editor) 2>&1); then
        pass "running up reuses the sandbox"
    else
        fail "running up failed: $relaunch_output"
    fi
    assert_eq "reuse preserves container identity" "$container_id" "$(podman container inspect "$ctr" --format "{{.Id}}")"
    assert_eq "reuse preserves SSH generation" "$generation_before" "$(find "$generation_dir" -type f -exec cksum {} + | sort)"
    if [[ "$stage" = debian ]]; then
        # shellcheck disable=SC2016  # Expanded by the remote shell.
        assert_ssh "$ssh_cfg" "$ctr" 'changed build inputs do not rebuild on reuse' 'test "$(cat /rebuild-payload)" = initial'
    fi
    podman stop "$ctr" >/dev/null
    assert_status "$project_dir" stopped
    if (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf --no-editor); then
        pass "up resumes the stopped generation"
    else
        fail "up could not resume the stopped generation"
    fi
    assert_eq "resume preserves container identity" "$container_id" "$(podman container inspect "$ctr" --format "{{.Id}}")"
    assert_eq "resume preserves SSH generation" "$generation_before" "$(find "$generation_dir" -type f -exec cksum {} + | sort)"
    # shellcheck disable=SC2016
    assert_ssh "$ssh_cfg" "$ctr" "reuse and resume preserve home content" 'test "$(cat "$HOME/retention-marker")" = retained'
    if [[ "$stage" == egress ]]; then
        # Mixed and missing proxy recovery belong to the lifecycle matrix.
        test_phase_begin digest-refusals || return 1
        local digest malformed
        digest=$(podman container inspect "$ctr" --format '{{index .Config.Labels "jailbox.config-digest"}}')
        for malformed in '' invalid "$digest"$'\n'; do
            podman network create --label "jailbox.config-digest=$malformed" "${ctr}-net" >/dev/null
            if relaunch_output=$(cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf --no-editor 2>&1); then
                fail 'malformed digest on an out-of-mode network must refuse'
            elif [[ "$relaunch_output" == *'configuration digest'* || "$relaunch_output" == *'digest label'* ]]; then
                pass 'complete-inventory digest gate rejects malformed metadata'
            else
                fail "unexpected digest refusal: $relaunch_output"
            fi
            assert_eq 'digest refusal preserves development identity' "$container_id" "$(podman container inspect "$ctr" --format '{{.Id}}')"
            podman network rm "${ctr}-net" >/dev/null
        done
    fi

    test_phase_begin stop || return 1
    if (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" stop) >/dev/null 2>&1; then
        pass "stop removes the running sandbox"
    else
        fail "stop removes the running sandbox"
    fi
    if ! podman container exists "$ctr" 2>/dev/null && \
        ! podman container exists "${ctr}-proxy" 2>/dev/null; then
        pass "stop leaves no development or proxy container"
    else
        fail "stop leaves no development or proxy container"
    fi
    if podman volume exists "$volume_name" 2>/dev/null; then
        pass "stop preserves the home volume"
    else
        fail "stop preserves the home volume"
    fi
    # Stop ends the generation with its container; unrelated project runtime
    # state, such as the generated gitconfig, stays in the state directory.
    generation_dir=$(dirname "$ssh_cfg")
    if [[ ! -e "$generation_dir" ]] && [[ -d "$(dirname "$generation_dir")" ]]; then
        pass "stop removes the SSH generation and preserves the project state directory"
    else
        fail "stop removes the SSH generation and preserves the project state directory"
    fi
    if [[ "$stage" == "egress" ]]; then
        if ! podman network exists "${ctr}-net-internal" 2>/dev/null && \
            ! podman network exists "${ctr}-net-external" 2>/dev/null; then
            pass "stop removes the egress networks"
        else
            fail "stop removes the egress networks"
        fi
    elif ! podman network exists "${ctr}-net" 2>/dev/null; then
        pass "stop removes the project network"
    else
        fail "stop removes the project network"
    fi
    if (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" stop) >/dev/null 2>&1; then
        pass "repeated stop succeeds"
    else
        fail "repeated stop succeeds"
    fi

    if [[ "$stage" == egress ]]; then
        printf 'DEV_IMAGE=%s\nGIT_RELAY=off\nEDITOR=codium\nEGRESS_ALLOW=example.com\nREADONLY_PATHS=protected-policy\nPROTECTION_ANCHORS=jailbox.conf,config/runtime.conf\n' "$dev_image" > "$project_dir/config/runtime.conf"
    fi
    test_phase_begin frontend-relaunch || return 1
    # A bare launch after the explicit stop restores the positive editor-stub
    # coverage and proves that editor discovery changes only filtered policy.
    if (
        cd "$project_dir"
        PATH="$stub_dir:$PATH" "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf
    ) 2>&1; then
        pass "bare launch completes through the editor stub"
    else
        fail "bare launch through the editor stub failed"
        return 1
    fi
    # shellcheck disable=SC2016  # Expanded by the remote shell.
    assert_ssh "$ssh_cfg" "$ctr" "home content survives stop and relaunch" 'test "$(cat "$HOME/retention-marker")" = retained'
    if [[ "$stage" = debian ]]; then
        # shellcheck disable=SC2016  # Expanded by the remote shell.
        assert_ssh "$ssh_cfg" "$ctr" 'stop then launch incorporates copied build input' 'test "$(cat /rebuild-payload)" = changed'
        assert_eq 'stop then launch incorporates Containerfile changes' changed "$(podman exec "$ctr" printenv REBUILD_TEST)"
        local replacement_id
        replacement_id=$(e2e_ssh "$ssh_cfg" "$ctr" id -u) || return 1
        if [[ "$replacement_id" != "$previous_managed_id" ]]; then
            pass 'rebuilt image remaps managed UID'
        else
            fail 'rebuilt image remaps managed UID'
        fi
        assert_eq 'existing image account survives wrapper setup' "$previous_managed_id" "$(e2e_ssh "$ssh_cfg" "$ctr" id -u imageuser)"
        # shellcheck disable=SC2016 # Expanded inside the sandbox.
        assert_ssh "$ssh_cfg" "$ctr" 'remapped user can edit retained home and project' 'printf updated >> "$HOME/retention-marker" && test "$(cat "$HOME/retention-marker")" = retainedupdated && touch /home/jailbox/project/remapped-owner'
        assert_eq 'remapped project writes preserve host ownership' "$(id -u):$(id -g)" "$(stat -c '%u:%g' "$project_dir/remapped-owner")"

    fi
    if [[ -f "$settings_path" ]] && grep -Fq '"remote.SSH.configFile"' "$settings_path"; then
        pass "bare launch writes editor SSH settings"
    else
        fail "bare launch writes editor SSH settings"
    fi
    if [[ "$stage" == "egress" ]]; then
        if grep -Fxq '^example\.com$' "$filter_path" &&
            grep -Fxq '^github\.com$' "$filter_path" &&
            grep -Fxq '^githubusercontent\.com$' "$filter_path"; then
            pass "bare VSCodium launch adds editor bootstrap hosts"
        else
            fail "bare VSCodium launch adds editor bootstrap hosts"
        fi
        test_phase_begin frontend-attachment || return 1
        if bash "$JAILBOX_DIR/tests/lib/frontend-attachment.sh" "$JAILBOX_DIR" "$project_dir" "$ctr" "$log_dir/$stage.frontend" "$dev_image"; then
            pass 'filtered editor launch supports public exec and shell'
        else
            fail 'filtered editor launch supports public exec and shell'
        fi
    fi

    container_id=$(podman container inspect "$ctr" --format '{{.Id}}')
    if (cd "$project_dir" && PATH="$stub_dir:$PATH" "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf); then
        pass 'bare running reuse opens the editor after convergence'
    else
        fail 'bare running reuse failed'
    fi
    assert_eq 'bare reuse preserves container identity' "$container_id" "$(podman container inspect "$ctr" --format '{{.Id}}')"

    if (cd "$project_dir" && "$JAILBOX_DIR/src/jailbox" stop) >/dev/null 2>&1; then
        pass "stop removes the bare-launch sandbox"
    else
        fail "stop removes the bare-launch sandbox"
    fi
    test_phase_begin home-lifecycle || return 1
    assert_home_lifecycle "$project_dir" "$ctr" "$dev_image" || return 1
    if [[ "$stage" = egress ]]; then
        test_phase_begin home-setup || return 1
        if assert_home_setup "$project_dir" "$ctr" "$dev_image" "$log_dir/$stage.home-setup"; then
            pass 'file and machine home setup ran with restricted access and exact SSH input'
        else
            fail 'home setup under sandbox restrictions'
            return 1
        fi
        test_phase_begin host-forwarding || return 1
        if assert_host_forwarding "$project_dir" "$ctr" "$dev_image" "$log_dir/$stage.forwarding"; then
            pass 'host forwarding uses the pinned SSH connection and preserves binary and Git streams'
        else
            fail 'host forwarding through the real sandbox'
            return 1
        fi
        test_phase_begin git-relay || return 1
        if assert_git_relay "$project_dir" "$ctr" "$dev_image" "$log_dir/$stage.git-relay"; then
            pass 'a Git checkout gets a sandbox clone, a checked relay to its remote and a host review remote'
        else
            fail 'Git relay through the real sandbox'
            return 1
        fi
    fi
}

assert_home_setup() (
    local project=$1 prefix=$2 image=$3 log=$4 mode status=0
    cd "$project" || return 1
    cp "$JAILBOX_DIR/tests/fixtures/home-setup/setup.sh" setup-home.sh || return 1
    cp "$JAILBOX_DIR/tests/fixtures/home-setup/provider.sh" setup-input.sh || return 1
    chmod 755 setup-home.sh setup-input.sh || return 1
    printf 'DEV_IMAGE=%s\nGIT_RELAY=off\nHOME_SETUP_SCRIPT=setup-home.sh\nSETUP_INPUT_SCRIPT=setup-input.sh\nEGRESS_ALLOW=example.com\n' "$image" > setup.conf || return 1
    local key
    for key in "${!JAILBOX_CONFIG_@}"; do unset "$key"; done
    export JAILBOX_TEST_SETUP_HOST_SESSION=host-only
    # shellcheck disable=SC2030,SC2031 # Each subshell owns its fixture policy.
    export JAILBOX_CONFIG_GIT_RELAY=off
    for mode in file machine; do
        case "$mode" in
            file)
                "$JAILBOX_DIR/src/jailbox" --config setup.conf --no-editor > "$log.$mode" 2>&1 || status=$?
                ;;
            machine)
                JAILBOX_CONFIG_DEV_IMAGE="$image" JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com \
                    JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=setup-input.sh \
                    "$JAILBOX_DIR/src/jailbox" up > "$log.$mode" 2>&1 || status=$?
                ;;
        esac
        if [[ "$status" != 0 ]]; then cat "$log.$mode" >&2; fail "$mode home setup"; return 1; fi
        # Compare the test bytes inside the sandbox without printing them.
        if ! printf 'test-home-setup-private-input\000\377\n\n' |
            ssh -T -F "$(jailbox_ssh_config "$project")" "$prefix" 'cmp - /home/jailbox/setup-input'; then
            fail "$mode home setup changed provider bytes"; return 1
        fi
        podman container inspect "$prefix" "$prefix-proxy" > "$log.$mode.containers" || return 1
        podman volume inspect "$prefix-home" > "$log.$mode.volume" || return 1
        if grep -aFq 'test-home-setup-private-input' "$log.$mode" "$log.$mode.containers" "$log.$mode.volume"; then
            fail "$mode home setup exposed provider bytes in logs or metadata"; return 1
        fi
        if [[ "$mode" = machine ]]; then
            # A host rename can move a live file bind away from its old path.
            mv setup-input.sh setup-input.renamed || return 1
            printf 'edited without a shebang\n' > setup-home.sh || return 1
            chmod 644 setup-home.sh || return 1
            JAILBOX_CONFIG_DEV_IMAGE="$image" JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com \
                JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=setup-input.sh \
                "$JAILBOX_DIR/src/jailbox" connection-info > "$log.connection" || return 1
        fi
        "$JAILBOX_DIR/src/jailbox" stop || return 1
    done
)

# The project becomes a Git checkout with a host-owned bare remote. Host Git
# uses a disposable identity and no real user configuration. The checkout's
# git-remote-jailbox link serves the host review remote.
assert_git_relay() (
    local project=$1 prefix=$2 image=$3 log=$4 key upstream tip blob search container_id
    local cli="$JAILBOX_DIR/src/jailbox"
    mkdir -p "$log" || return 1
    cd "$project" || return 1
    for key in "${!JAILBOX_CONFIG_@}" "${!GIT_@}"; do unset "$key"; done
    search="$JAILBOX_DIR/src:$PATH"
    local -a host=(env "GIT_CONFIG_GLOBAL=$log/gitconfig" GIT_CONFIG_NOSYSTEM=1 "PATH=$search")
    local -a sandbox=(podman exec -w /home/jailbox/project "$prefix")
    local -a direct=("${host[@]}" "JAILBOX_CONFIG_DEV_IMAGE=$image" JAILBOX_CONFIG_GIT_RELAY=direct
        JAILBOX_CONFIG_READONLY_PATHS_0=protected JAILBOX_CONFIG_READONLY_PATHS_1=protected-dir
        JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=review-file JAILBOX_CONFIG_EPHEMERAL_HOME=true
        JAILBOX_CONFIG_HIDDEN_PATHS_0=relay-hidden-file JAILBOX_CONFIG_HIDDEN_PATHS_1=relay-hidden-dir JAILBOX_CONFIG_HIDDEN_PATHS_2=relay-hidden-absent
        JAILBOX_CONFIG_HOME_SETUP_SCRIPT=relay-setup/home.sh "$cli")
    local -a hold=("${host[@]}" "JAILBOX_CONFIG_DEV_IMAGE=$image" JAILBOX_CONFIG_READONLY_PATHS_0=protected
        JAILBOX_CONFIG_HIDDEN_PATHS_0=relay-hidden-file JAILBOX_CONFIG_HIDDEN_PATHS_1=relay-hidden-dir JAILBOX_CONFIG_HIDDEN_PATHS_2=relay-hidden-absent
        JAILBOX_CONFIG_WRITABLE_PATHS_0=lane JAILBOX_CONFIG_EPHEMERAL_HOME=true
        JAILBOX_CONFIG_HOME_SETUP_SCRIPT=relay-tracked-setup/home.sh "$cli")
    # Previous test phases may have left a persistent home. The relay
    # fixture uses fresh homes to verify trusted, separately staged launch inputs.
    "${host[@]}" "$cli" --clean || return 1
    printf '[user]\n\tname = Fixture\n\temail = fixture@example.invalid\n[core]\n\texcludesFile = /dev/null\n' > "$log/gitconfig" || return 1
    upstream="$log/upstream.git"
    "${host[@]}" git init -q --bare -b main "$upstream" || return 1
    "${host[@]}" git init -q || return 1
    printf 'host policy\n' > protected || return 1
    mkdir protected-dir || return 1
    printf 'original\n' > protected-dir/file || return 1
    printf 'review baseline\n' > review-file || return 1
    mkdir -p .git/info || return 1
    printf 'relay-hidden-file\nrelay-hidden-dir/\nrelay-hidden-absent\n' >> .git/info/exclude || return 1
    printf 'hidden file fixture\n' > relay-hidden-file || return 1
    mkdir relay-hidden-dir || return 1
    printf 'hidden directory fixture\n' > relay-hidden-dir/marker || return 1
    mkdir lane || return 1
    printf 'base\n' > lane/work || return 1
    mkdir relay-tracked-setup || return 1
    # shellcheck disable=SC2016 # Expanded by the sandbox setup script.
    printf '#!/bin/sh\ntest "$PWD" = /home/jailbox/project || exit 1\nprintf committed-input > "$HOME/relay-marker"\n' > relay-tracked-setup/home.sh || return 1
    chmod 755 relay-tracked-setup/home.sh || return 1
    "${host[@]}" git add -A || return 1
    "${host[@]}" git commit -qm fixture || return 1
    "${host[@]}" git branch -M main || return 1
    "${host[@]}" git remote add origin "$upstream" || return 1
    "${host[@]}" git remote add obsolete "$upstream" || return 1
    "${host[@]}" git push -q -u origin main || return 1
    printf 'uncommitted host work\n' > host-only || return 1
    mkdir relay-setup || return 1
    # shellcheck disable=SC2016 # HOME is expanded inside the sandbox.
    printf '#!/bin/sh\ntest "$PWD" = /home/jailbox/project || exit 1\nprintf host-input > "$HOME/relay-marker"\n' > relay-setup/home.sh || return 1
    chmod 755 relay-setup/home.sh || return 1
    "${direct[@]}" up > "$log/up" 2>&1 || { cat "$log/up" >&2; return 1; }
    grep -Fq 'Only committed work is copied' "$log/up" || return 1
    [[ $("${sandbox[@]}" git config --local --get remote.origin.url) = 'ext::/usr/local/lib/jailbox/jailbox-container dev git origin %S' ]] || return 1
    "${sandbox[@]}" git config --local --get remote.obsolete.url >/dev/null || return 1
    "${sandbox[@]}" git remote add personal /tmp/personal.git || return 1
    if "${sandbox[@]}" test -e host-only; then return 1; fi
    # shellcheck disable=SC2016 # HOME is expanded inside the sandbox.
    [[ $("${sandbox[@]}" /bin/sh -c 'cat "$HOME/relay-marker"') = host-input ]] || return 1
    if "${sandbox[@]}" test -e relay-setup/home.sh; then return 1; fi
    if "${sandbox[@]}" /bin/sh -c 'printf x >> protected' 2>/dev/null; then return 1; fi
    # Independent clone: host-only paths stay absent, with no mask points.
    "${sandbox[@]}" /bin/sh -c 'test ! -e relay-hidden-file &&
        test ! -e relay-hidden-dir && test ! -e relay-hidden-absent' || return 1
    "${sandbox[@]}" /bin/sh -c 'printf local > relay-hidden-absent' || return 1
    [[ ! -e relay-hidden-absent ]] || return 1
    [[ $(cat relay-hidden-file) = 'hidden file fixture' &&
        $(cat relay-hidden-dir/marker) = 'hidden directory fixture' ]] || return 1
    "${sandbox[@]}" git fetch -q origin || return 1
    "${sandbox[@]}" /bin/sh -c 'git checkout -q -b relay &&
        dd if=/dev/urandom of=work bs=1048576 count=4 2>/dev/null && git add work &&
        git commit -qm work && git push -q -u origin relay' || return 1
    "${sandbox[@]}" cat work > "$log/sandbox-work" || return 1
    "${host[@]}" git --git-dir="$upstream" show refs/heads/relay:work > "$log/published-work" || return 1
    cmp -s "$log/sandbox-work" "$log/published-work" || return 1
    python3 "$JAILBOX_DIR/tests/lib/forwarding-git-cancellation.py" \
        "$(jailbox_ssh_config "$project")" "$prefix" "$upstream" "$log/relay-cancel.pid" || return 1
    for key in cancelled disconnected; do
        if "${host[@]}" git --git-dir="$upstream" rev-parse -q --verify "refs/heads/$key" >/dev/null; then return 1; fi
    done
    "${sandbox[@]}" git fetch -q origin || return 1
    tip=$("${sandbox[@]}" git rev-parse HEAD) || return 1
    [[ $("${host[@]}" git --git-dir="$upstream" rev-parse refs/heads/relay) = "$tip" ]] || return 1
    # Relay operations leave the host repository unchanged.
    if "${host[@]}" git rev-parse -q --verify refs/remotes/origin/relay > /dev/null; then return 1; fi
    # A commit changing a read-only path is refused even without editing it.
    blob=$(printf 'changed\n' | "${sandbox[@]}" git hash-object -w --stdin) || return 1
    "${sandbox[@]}" git update-index --cacheinfo "100644,$blob,protected" || return 1
    "${sandbox[@]}" git commit -qm sneaky || return 1
    if "${sandbox[@]}" git push origin relay > "$log/protected" 2>&1; then return 1; fi
    grep -Fq 'read-only path' "$log/protected" || return 1
    [[ $("${host[@]}" git --git-dir="$upstream" rev-parse refs/heads/relay) = "$tip" ]] || return 1
    "${sandbox[@]}" git reset -q --soft HEAD~1 || return 1
    "${sandbox[@]}" git reset -q || return 1
    # The host fetches checked sandbox branches without touching its own.
    "${host[@]}" git fetch -q jailbox || return 1
    [[ $("${host[@]}" git rev-parse refs/remotes/jailbox/relay) = "$tip" ]] || return 1
    [[ $("${host[@]}" git symbolic-ref HEAD) = refs/heads/main ]] || return 1
    # Review-required edits are ordinary Git changes. The sandbox cannot
    # publish them, but the host can fetch, inspect and publish the exact tip.
    "${sandbox[@]}" git switch -c review-work || return 1
    "${sandbox[@]}" /bin/sh -c 'printf reviewed > review-file && git add review-file && git commit -qm review' || return 1
    if "${sandbox[@]}" git push origin review-work > "$log/review-push" 2>&1; then return 1; fi
    grep -Fq 'review-required path' "$log/review-push" || return 1
    local before_status before_head review_tip
    before_status=$("${host[@]}" git status --porcelain) || return 1
    before_head=$("${host[@]}" git rev-parse HEAD) || return 1
    "${host[@]}" git fetch jailbox > "$log/review-fetch" 2>&1 || return 1
    grep -Fq 'requires review of "review-file"' "$log/review-fetch" || return 1
    review_tip=$("${host[@]}" git rev-parse refs/remotes/jailbox/review-work) || return 1
    [[ "$review_tip" = "$("${sandbox[@]}" git rev-parse HEAD)" ]] || return 1
    [[ $("${host[@]}" git status --porcelain) = "$before_status" && $("${host[@]}" git rev-parse HEAD) = "$before_head" ]] || return 1
    "${host[@]}" git diff "$before_head" "$review_tip" -- review-file > "$log/review-diff" || return 1
    "${host[@]}" git push origin "$review_tip:refs/heads/reviewed" || return 1
    "${sandbox[@]}" git switch relay || return 1
    "${sandbox[@]}" git switch -c hidden-work || return 1
    "${sandbox[@]}" git add -f relay-hidden-absent || return 1
    "${sandbox[@]}" git commit -qm hidden-work || return 1
    if "${sandbox[@]}" git push origin hidden-work > "$log/hidden-push" 2>&1; then return 1; fi
    grep -Fq 'read-only path "relay-hidden-absent"' "$log/hidden-push" || return 1
    "${host[@]}" git fetch jailbox > "$log/hidden-fetch" 2>&1 || return 1
    if "${host[@]}" git rev-parse --verify refs/remotes/jailbox/hidden-work >/dev/null 2>&1; then return 1; fi
    "${sandbox[@]}" git switch relay || return 1
    "${sandbox[@]}" /bin/sh -c 'printf local > relay-hidden-absent' || return 1
    # Reusing a running relay preserves its generation and live connection.
    # An externally stopped internal-only container gets fresh forwarding
    # without replacing the container or losing clone work.
    "${sandbox[@]}" /bin/sh -c 'printf kept > uncommitted' || return 1
    container_id=$(podman container inspect "$prefix" --format '{{.Id}}') || return 1
    cp .git/info/exclude "$log/saved-excludes" || return 1
    printf '' > .git/info/exclude || return 1
    for key in up validate; do
        if "${direct[@]}" "$key" > "$log/ignore-$key" 2>&1; then return 1; fi
        grep -Fq 'not ignored by Git' "$log/ignore-$key" || return 1
    done
    cp "$log/saved-excludes" .git/info/exclude || return 1
    "${direct[@]}" up > "$log/reuse" 2>&1 || { cat "$log/reuse" >&2; return 1; }
    [[ $(podman container inspect "$prefix" --format '{{.Id}}') = "$container_id" ]] || return 1
    [[ $("${sandbox[@]}" cat uncommitted) = kept ]] || return 1
    "${sandbox[@]}" git fetch -q origin || return 1
    podman stop "$prefix" >/dev/null || return 1
    printf '' > .git/info/exclude || return 1
    if "${direct[@]}" up > "$log/ignore-resume" 2>&1; then return 1; fi
    grep -Fq 'not ignored by Git' "$log/ignore-resume" || return 1
    [[ $(podman container inspect "$prefix" --format '{{.Id}}') = "$container_id" ]] || return 1
    cp "$log/saved-excludes" .git/info/exclude || return 1
    "${direct[@]}" up > "$log/resume" 2>&1 || { cat "$log/resume" >&2; return 1; }
    [[ $(podman container inspect "$prefix" --format '{{.Id}}') = "$container_id" ]] || return 1
    [[ $("${sandbox[@]}" cat uncommitted) = kept ]] || return 1
    "${sandbox[@]}" git fetch -q origin || return 1
    "${host[@]}" "$cli" stop || return 1
    "${host[@]}" git fetch jailbox > "$log/stopped" 2>&1 || return 1
    grep -Fq 'Sandbox stopped' "$log/stopped" || return 1
    "${host[@]}" git remote rename obsolete replacement || return 1
    # The first launch used a completely untracked setup directory. This
    # launch stages a tracked host script whose contents differ from HEAD.
    # shellcheck disable=SC2016 # HOME is expanded inside the sandbox.
    printf '#!/bin/sh\ntest "$PWD" = /home/jailbox/project || exit 1\nprintf changed-host-input > "$HOME/relay-marker"\n' > relay-tracked-setup/home.sh || return 1
    "${hold[@]}" up > "$log/up-hold" 2>&1 || { cat "$log/up-hold" >&2; return 1; }
    if "${sandbox[@]}" git config --local --get remote.obsolete.url; then return 1; fi
    [[ $("${sandbox[@]}" git config --local --get remote.replacement.url) = 'ext::/usr/local/lib/jailbox/jailbox-container dev git replacement %S' ]] || return 1
    [[ $("${sandbox[@]}" git config --local --get remote.personal.url) = /tmp/personal.git ]] || return 1
    [[ $("${sandbox[@]}" git config --local --get branch.relay.remote) = origin ]] || return 1
    [[ $("${sandbox[@]}" cat uncommitted) = kept ]] || return 1
    "${sandbox[@]}" /bin/sh -c 'test ! -e relay-hidden-file &&
        test ! -e relay-hidden-dir && test -f relay-hidden-absent' || return 1
    if "${sandbox[@]}" mkdir relay-hidden-dir 2>/dev/null; then return 1; fi
    # shellcheck disable=SC2016 # HOME is expanded inside the sandbox.
    [[ $("${sandbox[@]}" /bin/sh -c 'cat "$HOME/relay-marker"') = changed-host-input ]] || return 1
    if "${sandbox[@]}" /bin/sh -c 'printf x >> relay-tracked-setup/home.sh' 2>/dev/null; then return 1; fi
    "${sandbox[@]}" grep -Fq committed-input relay-tracked-setup/home.sh || return 1
    [[ -z $("${sandbox[@]}" git status --porcelain -- relay-tracked-setup/home.sh) ]] || return 1
    "${host[@]}" git show HEAD:relay-tracked-setup/home.sh | grep -Fq committed-input || return 1
    grep -Fq changed-host-input relay-tracked-setup/home.sh || return 1
    if "${sandbox[@]}" test -e host-only; then return 1; fi
    # Writable lanes leave tracked files protected while the private clone's
    # Git metadata remains writable.
    "${sandbox[@]}" /bin/sh -c 'printf lane-work > lane/work && git add lane/work && git commit -qm lane-work' || return 1
    if "${sandbox[@]}" git push origin relay:refs/heads/held > "$log/hold" 2>&1; then return 1; fi
    grep -Fq 'GIT_RELAY=hold refuses pushes' "$log/hold" || return 1
    "${sandbox[@]}" git fetch -q origin || return 1
    "${host[@]}" "$cli" stop || return 1
    # General host forwarding is incompatible with the active relay.
    printf '[hostname]\nallow\n' > relay-host-policy || return 1
    chmod 644 relay-host-policy || return 1
    for key in up up-maintain validate; do
        if JAILBOX_CONFIG_HOST_COMMAND_POLICY=relay-host-policy "${hold[@]}" "$key" > "$log/mixed-$key" 2>&1; then return 1; fi
        grep -Fq 'HOST_COMMAND_POLICY requires an inactive Git relay' "$log/mixed-$key" || return 1
    done
    local -a update=("${host[@]}" "JAILBOX_CONFIG_DEV_IMAGE=$image" JAILBOX_CONFIG_GIT_RELAY=direct
        JAILBOX_CONFIG_READONLY_PATHS_0=protected JAILBOX_CONFIG_READONLY_PATHS_1=protected-dir
        JAILBOX_CONFIG_HIDDEN_PATHS_0=relay-hidden-file JAILBOX_CONFIG_HIDDEN_PATHS_1=relay-hidden-dir JAILBOX_CONFIG_HIDDEN_PATHS_2=relay-hidden-absent
        JAILBOX_CONFIG_REVIEW_REQUIRED_PATHS_0=review-file JAILBOX_CONFIG_EPHEMERAL_HOME=true "$cli")
    printf 'updated upstream\n' > protected || return 1
    printf 'updated upstream directory\n' > protected-dir/file || return 1
    "${host[@]}" git add protected protected-dir/file || return 1
    "${host[@]}" git commit -qm 'upstream update' || return 1
    "${host[@]}" git push origin main || return 1
    "${update[@]}" up-maintain > "$log/maintenance" 2>&1 || { cat "$log/maintenance" >&2; return 1; }
    grep -Fq 'maintenance mode lifts project read-only mount protection' "$log/maintenance" || return 1
    "${sandbox[@]}" /bin/sh -c 'test ! -e relay-hidden-file &&
        test ! -e relay-hidden-dir && mkdir relay-hidden-dir && rmdir relay-hidden-dir' || return 1
    "${sandbox[@]}" git switch main || return 1
    "${sandbox[@]}" git pull --ff-only origin main || return 1
    "${sandbox[@]}" grep -Fxq 'updated upstream' protected || return 1
    "${sandbox[@]}" git checkout HEAD~1 -- protected protected-dir || return 1
    "${sandbox[@]}" git reset --hard HEAD || return 1
    "${sandbox[@]}" git switch -c maintenance-rebase HEAD~1 || return 1
    "${sandbox[@]}" /bin/sh -c 'printf rebase > lane/rebase-file && git add lane/rebase-file && git commit -qm rebase' || return 1
    "${sandbox[@]}" git rebase main || return 1
    "${sandbox[@]}" git switch -c maintenance-merge main~1 || return 1
    "${sandbox[@]}" /bin/sh -c 'printf merge > lane/merge-file && git add lane/merge-file && git commit -qm merge' || return 1
    "${sandbox[@]}" git merge --no-edit main || return 1
    "${sandbox[@]}" git switch main || return 1
    "${sandbox[@]}" git switch -c maintenance-review || return 1
    "${sandbox[@]}" /bin/sh -c 'printf maintenance-review > review-file && git add review-file && git commit -qm review' || return 1
    if "${sandbox[@]}" git push origin maintenance-review > "$log/maintenance-review-push" 2>&1; then return 1; fi
    grep -Fq 'review-required path' "$log/maintenance-review-push" || return 1
    "${sandbox[@]}" git switch main || return 1
    "${sandbox[@]}" git switch -c maintenance-protected || return 1
    "${sandbox[@]}" /bin/sh -c 'printf maintenance-edit > protected && git add protected && git commit -qm protected-edit' || return 1
    if "${sandbox[@]}" git push origin maintenance-protected > "$log/maintenance-protected-push" 2>&1; then return 1; fi
    grep -Fq 'read-only path' "$log/maintenance-protected-push" || return 1
    "${host[@]}" git fetch origin || return 1
    "${host[@]}" git fetch jailbox > "$log/maintenance-review-fetch" 2>&1 || return 1
    grep -Fq 'requires review of "review-file"' "$log/maintenance-review-fetch" || return 1
    "${host[@]}" git rev-parse --verify refs/remotes/jailbox/maintenance-review >/dev/null || return 1
    if "${host[@]}" git rev-parse --verify refs/remotes/jailbox/maintenance-protected >/dev/null 2>&1; then return 1; fi
    "${sandbox[@]}" git switch main || return 1
    "${host[@]}" "$cli" stop || return 1
    "${update[@]}" up > "$log/normal-after-maintenance" 2>&1 || { cat "$log/normal-after-maintenance" >&2; return 1; }
    "${sandbox[@]}" grep -Fxq 'updated upstream' protected || return 1
    "${sandbox[@]}" grep -Fxq 'updated upstream directory' protected-dir/file || return 1
    if "${sandbox[@]}" /bin/sh -c 'printf x >> protected' 2>/dev/null; then return 1; fi
    if "${sandbox[@]}" /bin/sh -c 'printf x >> protected-dir/file' 2>/dev/null; then return 1; fi
    "${host[@]}" "$cli" stop || return 1
    # --clean removes the review remote and the clone.
    "${host[@]}" "$cli" --clean || return 1
    if "${host[@]}" git remote | grep -Fxq jailbox; then return 1; fi
    rm -rf .git protected protected-dir review-file host-only lane relay-setup relay-tracked-setup relay-hidden-file relay-hidden-dir relay-host-policy
)

# Use a host-owned bare fixture and a native Git client. The only host commands
# authorized by this fixture are the two Git transfer services on that repository.
forwarding_fixture_git() (
    local key
    for key in "${!GIT_@}"; do unset "$key"; done
    export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
    git -c core.hooksPath=/dev/null -c init.templateDir= "$@"
)

prepare_forwarding_git() {
    local log=$1
    export FORWARDING_TEST_GIT_REPOSITORY="$log/git-destination.git"
    export FORWARDING_TEST_GIT_PID="$log/git-transfer.pid"
    cp "$JAILBOX_DIR/tests/fixtures/forwarding/git-transfer.py" "$log/bin/git-transfer-fixture" || return 1
    chmod 755 "$log/bin/git-transfer-fixture" || return 1
    mkdir -m 755 forward-git-client || return 1
    forwarding_fixture_git init --bare -q -b main "$FORWARDING_TEST_GIT_REPOSITORY" || return 1
    forwarding_fixture_git init -q -b main "$log/git-seed" || return 1
    # Incompressible bytes make both transfer directions exceed the forwarding
    # chunk size and OS pipe capacity rather than only the unpacked file size.
    dd if=/dev/urandom of="$log/git-seed/host.bin" bs=1048576 count=4 status=none || return 1
    forwarding_fixture_git -C "$log/git-seed" add host.bin || return 1
    forwarding_fixture_git -C "$log/git-seed" -c user.name=Fixture -c user.email=fixture@example.invalid \
        commit -qm seed || return 1
    forwarding_fixture_git -C "$log/git-seed" push -q "$FORWARDING_TEST_GIT_REPOSITORY" main || return 1
    printf '%s\n' '[git-transfer-fixture]' 'fallback false' \
        'allow git-upload-pack' 'allow git-receive-pack' >> host-policy
}

assert_forwarding_git() {
    local prefix=$1 config=$2 log=$3
    local -a client=(podman exec -w /home/jailbox/project/forward-git-client "$prefix")
    if "${client[@]}" git-transfer-fixture git-upload-pack unexpected > "$log/git-refusal" 2>&1; then
        return 1
    fi
    grep -Fq 'does not match' "$log/git-refusal" || return 1
    podman exec -i -w /home/jailbox/project/forward-git-client "$prefix" /bin/bash -s \
        < "$JAILBOX_DIR/tests/fixtures/forwarding/git-client.sh" || return 1
    "${client[@]}" cat host.bin > "$log/git-received" || return 1
    cmp -s "$log/git-seed/host.bin" "$log/git-received" || return 1
    "${client[@]}" cat sandbox.bin > "$log/git-sent" || return 1
    forwarding_fixture_git --git-dir="$FORWARDING_TEST_GIT_REPOSITORY" \
        show refs/heads/transfer:sandbox.bin > "$log/git-published" || return 1
    cmp -s "$log/git-sent" "$log/git-published" || return 1
    python3 "$JAILBOX_DIR/tests/lib/forwarding-git-cancellation.py" \
        "$config" "$prefix" "$FORWARDING_TEST_GIT_PID" || return 1
    "${client[@]}" env GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git fetch origin || return 1
    "${client[@]}" forwarded-command terminal | grep -Fxq 'False False False'
}

assert_host_forwarding() (
    local project=$1 prefix=$2 image=$3 log=$4 mode status config generation state key
    mkdir -p "$log/bin" || return 1
    cp "$JAILBOX_DIR/tests/fixtures/forwarding/host-command.py" "$log/bin/forwarded-command" || return 1
    chmod 755 "$log/bin/forwarded-command" || return 1
    cd "$project" || return 1
    mkdir -p forward-sub || return 1
    mkdir -p forward-hidden-parent/hidden .git/info || return 1
    # This stage uses the host checkout. Keep the hidden fixture untracked
    # even after the rename exercised below and the later relay fixture's add.
    printf '/forward-hidden-parent/hidden/\n/forward-moved-parent/hidden/\n' >> .git/info/exclude || return 1
    chmod 755 forward-hidden-parent forward-hidden-parent/hidden || return 1
    printf 'test argument\n' > forwarding-marker || return 1
    printf 'hidden fixture\n' > forward-hidden-parent/hidden/forwarding-marker || return 1
    mkdir -m 755 local-bin || return 1
    # The local counterpart is selected only on eligible refusal or outside the project.
    # shellcheck disable=SC2016 # Executed by the sandbox shell.
    printf '%s\n' '#!/bin/sh' 'printf "%s\n" "$PWD" "$LOCAL_MARKER" "$@"' 'cat' 'exit 37' > local-bin/forwarded-command || return 1
    chmod 755 local-bin/forwarded-command || return 1
    ln -s /run/jailbox-sshd/host-commands shim-alias || return 1
    printf '%s\n' '[forwarded-command]' 'allow directory ../forwarding-marker' 'allow directory forwarding-marker' \
        'allow stream' 'allow terminal' 'allow status 37' 'log all' \
        '[forwarded-command disabled]' 'fallback false' \
        '[forwarded-command args]' 'insert "inserted arg"' 'allow {{.*}}' > host-policy || return 1
    prepare_forwarding_git "$log" || return 1
    chmod 644 host-policy || return 1
    printf 'DEV_IMAGE=%s\nGIT_RELAY=off\nHOST_COMMAND_POLICY=host-policy\nPROTECTION_ANCHORS=jailbox.conf,forward.conf\nHIDDEN_PATHS=forward-hidden-parent/hidden\n' \
        "$image" > forward.conf || return 1
    for key in "${!JAILBOX_CONFIG_@}"; do unset "$key"; done
    export PATH="$log/bin:$PATH" FORWARDING_TEST_HOST=launch-time-host
    # shellcheck disable=SC2030,SC2031 # Each subshell owns its fixture policy.
    export JAILBOX_CONFIG_GIT_RELAY=off
    local cli="$JAILBOX_DIR/src/jailbox"
    local -a machine=(env "JAILBOX_CONFIG_DEV_IMAGE=$image" JAILBOX_CONFIG_HOST_COMMAND_POLICY=host-policy
        JAILBOX_CONFIG_HIDDEN_PATHS_0=forward-hidden-parent/hidden
        JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf JAILBOX_CONFIG_PROTECTION_ANCHORS_1=forward.conf "$cli")
    config=$(jailbox_ssh_config "$project") || return 1
    state=$(dirname "$(dirname "$config")")/forwarding
    # A present policy file alone grants nothing.
    env JAILBOX_CONFIG_DEV_IMAGE="$image" "$cli" up || return 1
    [[ ! -e "$state" ]] || return 1
    if podman exec "$prefix" /bin/bash -c 'command -v forwarded-command'; then return 1; fi
    if podman exec "$prefix" /bin/bash -c 'command -v git-transfer-fixture'; then return 1; fi
    "$cli" stop || return 1
    for mode in file machine; do
        case "$mode" in
            file) "$cli" --config forward.conf --no-editor || return 1 ;;
            machine) "${machine[@]}" up || return 1 ;;
        esac
        printf 'binary\0\377stdin\n\n' > "$log/input"
        printf 'error\0\377\n' > "$log/expected-error"
        status=0
        "${machine[@]}" exec forwarded-command stream < "$log/input" > "$log/output" 2> "$log/error" || status=$?
        [[ $status = 42 ]] && cmp -s "$log/input" "$log/output" && cmp -s "$log/expected-error" "$log/error" || return 1
        printf '%s\n' "$project/forward-sub" launch-time-host 'test argument' > "$log/expected-directory"
        ssh -T -F "$config" "$prefix" \
            'cd /home/jailbox/project/forward-sub && FORWARDING_TEST_HOST=container forwarded-command directory ../forwarding-marker' \
            > "$log/output" || return 1
        cmp -s "$log/expected-directory" "$log/output" || return 1
        printf 'inserted arg\0original\0' > "$log/expected-args"
        "${machine[@]}" exec forwarded-command args original > "$log/output" 2> "$log/error" || return 1
        cmp -s "$log/expected-args" "$log/output" && [[ ! -s "$log/error" ]] || return 1
        ssh -tt -F "$config" "$prefix" \
            'cd /home/jailbox/project && exec bash -lc "forwarded-command terminal"' </dev/null |
            tr -d '\r' | grep -Fxq 'False False False' || return 1
        if ssh -T -F "$config" "$prefix" \
            'cd /home/jailbox/project && forwarded-command stream --unexpected'; then return 1; fi
        status=0
        printf 'local stdin\n' | podman exec -i -w /home/jailbox/project "$prefix" /bin/bash -c '
            PATH="$PATH:$PWD/shim-alias:$PWD/local-bin" LOCAL_MARKER=local forwarded-command unknown "two words"' \
            > "$log/local-output" 2> "$log/local-error" || status=$?
        [[ "$status" = 37 && ! -s "$log/local-error" ]] || return 1
        printf '%s\n' /home/jailbox/project local unknown 'two words' 'local stdin' > "$log/local-expected"
        cmp -s "$log/local-output" "$log/local-expected" || return 1
        if podman exec -w /home/jailbox/project "$prefix" /bin/bash -c '
            PATH="$PATH:$PWD/local-bin" forwarded-command disabled' > "$log/local-output" 2> "$log/local-error"; then return 1; fi
        [[ ! -s "$log/local-output" ]] && grep -Fq 'does not match' "$log/local-error" || return 1
        podman exec -t -w /home/jailbox/project "$prefix" forwarded-command terminal > "$log/terminal-output" 2>&1 || return 1
        printf '%s\n' '[HOST]' 'False False False' > "$log/terminal-expected"
        tr -d '\r' < "$log/terminal-output" | cmp -s - "$log/terminal-expected" || return 1
        status=0
        podman exec -t -w /home/jailbox/project "$prefix" forwarded-command status 37 \
            > "$log/terminal-output" 2>&1 || status=$?
        [[ "$status" = 37 ]] && tr -d '\r' < "$log/terminal-output" | grep -Fxq '[HOST]' || return 1

        if [[ "$mode" = machine ]]; then
            assert_forwarding_git "$prefix" "$config" "$log" || return 1
        fi
        if ssh -T -F "$config" "$prefix" \
            'cd /home/jailbox/project && printf changed > host-policy' 2>/dev/null; then return 1; fi
        generation=$(cat "${config%/*}/container-id") || return 1
        "${machine[@]}" up || return 1
        [[ $(cat "${config%/*}/container-id") = "$generation" ]] || return 1
        printf '# edited on the host\n' >> host-policy || return 1
        if "${machine[@]}" up > "$log/refusal" 2>&1; then return 1; fi
        grep -Fq 'jailbox stop' "$log/refusal" || return 1
        # The original snapshot still authorizes this invocation.
        status=0
        podman exec -i -w /home/jailbox/project "$prefix" forwarded-command stream \
            < "$log/input" > "$log/output" 2> "$log/error" || status=$?
        [[ $status = 42 ]] && cmp -s "$log/input" "$log/output" || return 1
        "$cli" stop || return 1
        [[ ! -e "$state" ]] || return 1
    done
    "${machine[@]}" up || return 1
    podman exec "$prefix" /bin/rm /run/jailbox-forward.sock || return 1
    if "${machine[@]}" up > "$log/refusal" 2>&1; then return 1; fi
    grep -Fq 'jailbox stop' "$log/refusal" || return 1
    if podman exec -w /home/jailbox/project "$prefix" forwarded-command stream > "$log/output" 2> "$log/error"; then return 1; fi
    grep -Fq 'service unavailable' "$log/error" || return 1
    status=0
    podman exec -w /tmp "$prefix" /bin/bash -c '
        PATH="$PATH:/home/jailbox/project/local-bin" LOCAL_MARKER=local forwarded-command disabled' \
        > "$log/local-output" 2> "$log/local-error" || status=$?
    [[ "$status" = 37 && ! -s "$log/local-error" ]] || return 1
    printf '%s\n' /tmp local disabled > "$log/local-expected"
    cmp -s "$log/local-output" "$log/local-expected" || return 1
    "$cli" stop || return 1
    "${machine[@]}" up || return 1
    "${machine[@]}" exec forwarded-command terminal | grep -Fxq 'False False False' || return 1
    # The mount follows its ancestor's rename. The host must still recognize
    # the backing directory, which the sandbox sees as empty.
    podman exec -w /home/jailbox/project "$prefix" /bin/bash -c '
        mv -- forward-hidden-parent forward-moved-parent &&
        test -d forward-moved-parent/hidden &&
        test ! -e forward-moved-parent/hidden/forwarding-marker
    ' || return 1
    [[ -f forward-moved-parent/hidden/forwarding-marker ]] || return 1
    if podman exec -w /home/jailbox/project/forward-moved-parent/hidden "$prefix" \
        forwarded-command directory forwarding-marker > "$log/output" 2> "$log/error"; then
        return 1
    fi
    [[ ! -s "$log/output" ]] && grep -Fq 'working directory is hidden by HIDDEN_PATHS' "$log/error" || return 1
    status=0
    podman exec -w /home/jailbox/project/forward-moved-parent/hidden "$prefix" /bin/bash -c '
        PATH="$PATH:/home/jailbox/project/local-bin" LOCAL_MARKER=local forwarded-command directory forwarding-marker' \
        > "$log/local-output" 2> "$log/local-error" || status=$?
    [[ "$status" = 37 && ! -s "$log/local-error" ]] || return 1
    printf '%s\n' /home/jailbox/project/forward-moved-parent/hidden local directory forwarding-marker > "$log/local-expected"
    cmp -s "$log/local-output" "$log/local-expected" || return 1
    "$cli" stop || return 1
    [[ ! -e "$state" ]]
)

# Exercise ephemeral generations and image cleanup across wrapper distributions.
# All names are the stage's already-ledgered exact project names.
assert_home_lifecycle() {
    local project="$1" prefix="$2" dev_image="$3" home
    home="$prefix-home"

    # Constructed home metadata and recovery now run in the shared lifecycle
    # matrix. Keep generation resume coverage across wrapper distributions.
    (cd "$project" && "$JAILBOX_DIR/src/jailbox" --clean) >/dev/null 2>&1 || {
        fail "clean before ephemeral launch"; return 1;
    }
    assert_status "$project" absent

    # Build a derived dev image so clean must remove its wrapper child first.
    # A derived tag suffices to exercise cleanup ordering; avoid a filesystem
    # change that would force another full wrapper package installation.
    printf 'FROM %s\n' "$dev_image" > "$project/Containerfile.home"
    if (cd "$project" && JAILBOX_CONFIG_DEV_CONTAINERFILE=Containerfile.home \
        JAILBOX_CONFIG_EPHEMERAL_HOME=true "$JAILBOX_DIR/src/jailbox" up); then
        if [ "$(podman volume inspect "$home" --format '{{index .Labels "jailbox.ephemeral-home"}}')" = true ]; then
            pass "launch records effective ephemeral retention"
        else
            fail "launch records effective ephemeral retention"
        fi
        local ssh_config generation_before
        ssh_config=$(jailbox_ssh_config "$project")
        generation_before=$(find "$(dirname "$ssh_config")" -type f -exec cksum {} + | sort)
        # shellcheck disable=SC2016
        ssh -F "$ssh_config" "$prefix" 'printf retained > "$HOME/ephemeral-marker"'
        podman stop "$prefix" >/dev/null
        if (cd "$project" && JAILBOX_CONFIG_DEV_CONTAINERFILE=Containerfile.home \
            JAILBOX_CONFIG_EPHEMERAL_HOME=true "$JAILBOX_DIR/src/jailbox" up); then
            pass 'up resumes an ephemeral generation'
        else
            fail 'ephemeral resume failed'
        fi
        assert_eq 'ephemeral resume preserves SSH identity' "$generation_before" \
            "$(find "$(dirname "$ssh_config")" -type f -exec cksum {} + | sort)"
        # shellcheck disable=SC2016
        assert_ssh "$ssh_config" "$prefix" 'ephemeral home survives resume' 'test "$(cat "$HOME/ephemeral-marker")" = retained'
        (cd "$project" && "$JAILBOX_DIR/src/jailbox" stop) >/dev/null 2>&1 || {
            fail "stop ephemeral generation"; return 1;
        }
        if ! podman volume exists "$home"; then
            pass "stop deletes the ephemeral generation's home"
        else
            fail "stop deletes the ephemeral generation's home"
        fi
        assert_status "$project" absent
    else
        fail "ephemeral generation launch"
    fi
    (cd "$project" && "$JAILBOX_DIR/src/jailbox" --clean) >/dev/null 2>&1 || {
        fail "clean derived dev image and wrapper"; return 1;
    }
    assert_status "$project" absent
    for home in "$prefix-dev" "$prefix-image" "$prefix-proxy"; do
        if podman image exists "$home"; then
            fail "clean removes derived image $home"
        else
            pass "clean removes derived image $home"
        fi
    done
    if podman image exists "$dev_image"; then
        pass "clean preserves external dev image"
    else
        fail "clean preserves external dev image"
    fi
}

# Keep isolated inventory resources in the runtime gate; adversarial lifecycle
# combinations and home-label retention expectations belong to the shared matrix.
assert_status() {
    local project="$1" expected="$2" output
    status_observation=$((status_observation + 1))
    output="$status_artifact_dir/$status_observation-$expected"
    printf '%s\n' "$expected" > "$output.expected" || return 1
    if (cd "$project" && "$JAILBOX_DIR/src/jailbox" status) > "$output.stdout" 2> "$output.stderr" &&
        cmp -s "$output.expected" "$output.stdout"; then
        pass "status reports $expected with exact framing"
    else
        fail "status did not report $expected with exact framing"
        return 1
    fi
}

assert_isolated_status_inventory() {
    local project="$1" image="$2" prefix kind name
    prefix=$(jailbox_container_name "$project") || return 1
    assert_status "$project" absent || return 1
    for kind in container network volume; do
        local -a names=()
        case "$kind" in
            container) names=("$prefix" "$prefix-proxy") ;;
            network) names=("$prefix-net" "$prefix-net-internal" "$prefix-net-external") ;;
            volume) names=("$prefix-home") ;;
        esac
        for name in "${names[@]}"; do
            case "$kind" in
                container) podman create --name "$name" --network none "$image" true >/dev/null || return 1 ;;
                network) podman network create --internal "$name" >/dev/null || return 1 ;;
                volume) podman volume create "$name" >/dev/null || return 1 ;;
            esac
            assert_status "$project" stopped || return 1
            podman "$kind" exists "$name" || { fail 'status removed inventory resource'; return 1; }
            case "$kind" in
                container) podman rm "$name" >/dev/null || return 1 ;;
                *) podman "$kind" rm "$name" >/dev/null || return 1 ;;
            esac
            assert_status "$project" absent || return 1
        done
    done
    podman tag "$image" "$prefix-image" || return 1
    assert_status "$project" absent || return 1
    podman image exists "$prefix-image" || { fail 'status removed image'; return 1; }
    podman image rm "$prefix-image" >/dev/null || return 1
}

# shellcheck source=tests/lib/stage-pool.sh
source "$JAILBOX_DIR/tests/lib/stage-pool.sh"
STAGE_WORKER_VARIABLES="stub_dir LEDGER_DIR LEDGER_FILE"

# ── main ──────────────────────────────────────────────────────────────────────

# The coordinator joins workers before releasing anything they may still use.
cleanup_headless_pool() {
    local status=$?
    trap - EXIT
    trap '' INT TERM HUP
    stage_pool_cancel || { ((status != 0)) || status=1; }
    test_progress_complete
    [[ -z "$stub_dir" ]] || rm -rf "$stub_dir"
    exit "$status"
}

main() {
    trap cleanup_headless_pool EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'exit 129' HUP
    if [[ "${1:-}" == "--help" || "${1:-}" == "-h" ]]; then
        usage; exit 0
    fi

    command -v podman     >/dev/null 2>&1 || die "podman is required"
    command -v ssh        >/dev/null 2>&1 || die "ssh is required"
    command -v ssh-keygen >/dev/null 2>&1 || die "ssh-keygen is required"
    command -v curl       >/dev/null 2>&1 || die "curl is required"
    command -v python3    >/dev/null 2>&1 || die "python3 is required"
    command -v git        >/dev/null 2>&1 || die "git is required"

    local stages=("$@")
    [ ${#stages[@]} -eq 0 ] && stages=("${ALL_STAGES[@]}")

    for s in "${stages[@]}"; do
        local valid=0
        for a in "${ALL_STAGES[@]}"; do [ "$s" = "$a" ] && valid=1 && break; done
        [ $valid -eq 1 ] || die "unknown stage '$s'. Valid: ${ALL_STAGES[*]}"
    done

    local required_image
    for stage in "${stages[@]}"; do
        required_image=$(stage_test_image "$stage")
        podman image exists "$required_image" 2>/dev/null || \
            die "$required_image not found - run tests/integration/wrapper-images.sh first"
    done

    ledger_begin_run e2e || die "could not initialize the test resource ledger"
    ledger_prune_stale_runs

    local log_dir rel_log_dir
    test_suite_directory "$JAILBOX_DIR" runtime headless || die 'could not create log directory'
    log_dir=$TEST_SUITE_LOG_DIR
    mkdir -p "$log_dir"
    write_run_meta "$log_dir"
    stub_dir=$(mktemp -d)
    mkdir "$stub_dir/ports"

    setup_stub_editor

    echo "jailbox e2e tests (parallel)"
    echo "Stages : ${stages[*]}"
    echo ""

    local pool_result=0
    run_stage_pool runtime "${JAILBOX_TEST_GATE:-runtime}" "$log_dir" run_e2e_case "${BASH_SOURCE[0]}" "${stages[@]}" || pool_result=1

    # Every stage has finished, so anything still standing under a recorded
    # name is this run's leftover. Whatever survives stays in the ledger for
    # the next run.
    ledger_sweep_own_run

    echo ""
    echo "──────────────────────────────────────────────────────────────────────"
    echo "Results: $STAGE_PASSED passed, $STAGE_FAILED failed"
    rel_log_dir=$(run_log_path "$log_dir")
    echo "Full logs: $rel_log_dir"
    if [[ "$STAGE_FAILED" -gt 0 ]]; then
        echo "Failed stage logs:"
        for stage in "${STAGE_FAILED_STAGES[@]}"; do
            echo "  $rel_log_dir/${stage}.log"
        done
    fi
    [[ $STAGE_FAILED -eq 0 && $pool_result -eq 0 ]] || exit 1
}

if [[ ${BASH_SOURCE[0]} = "$0" ]]; then main "$@"; fi
