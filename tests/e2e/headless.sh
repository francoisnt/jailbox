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

# shellcheck source=tests/lib/run-meta.sh
source "$JAILBOX_DIR/tests/lib/run-meta.sh"
# shellcheck source=tests/lib/resource-ledger.sh
source "$JAILBOX_DIR/tests/lib/resource-ledger.sh"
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

# Compare Podman's actual publication with every launch-time consumer.
check_ssh_port_agreement() {
    local config="$1" container="$2" generation mapping port
    generation=${config%/*}
    mapping=$(podman port "$container" 2222/tcp) || return 1
    [[ "$mapping" =~ ^127\.0\.0\.1:([1-9][0-9]{3,4})$ ]] || return 1
    port=${BASH_REMATCH[1]}
    ((port >= 1024 && port <= 65535)) || return 1
    [[ $(cat "${generation%/*}/ssh-port") = "$port" ]] || return 1
    grep -Fxq "    Port $port" "$config" || return 1
    [[ $(cat "$generation/known_hosts") = "[localhost]:$port $(cat "$generation/server/ssh_host_ed25519_key.pub")" ]] || return 1
    printf '%s\n' "$port"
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

# The Git relay needs remote Unix-socket forwards, which OpenSSH only allows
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
        (cd "$project_dir" && "$JAILBOX_DIR/src/jailcore" --clean 2>/dev/null || true)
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
    project_dir=$(mktemp -d "/tmp/jailbox-e2e-$stage.XXXXXX") || return 1
    # Before anything can create them, and outside the fixture directory.
    ledger_record_project_resources "$project_dir" || return 1
    export GIT_CONFIG_GLOBAL="$log_dir/$stage.gitconfig" GIT_CONFIG_NOSYSTEM=1
    git config --global user.name 'Runtime Fixture' || return 1
    git config --global user.email runtime@example.invalid || return 1
    git -C "$project_dir" init -q
    git -C "$project_dir" config user.name 'Local Fixture' || return 1
    git -C "$project_dir" config user.email local@example.invalid || return 1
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

    # The headless contract exercises a direct project mount, including raw
    # container resumes. The separate relay gate owns the Git clone contract.
    export JAILBOX_E2E_PROJECT="$project_dir" JAILBOX_CONFIG_GIT_RELAY=off

    test_phase_begin initial-launch || return 1
    # ── Phase 1: full jailbox pipeline ────────────────────────────────────────
    if (
        cd "$project_dir"
        JAILBOX_E2E_REJECT_EDITOR=1 PATH="$stub_dir:$PATH" \
            "$JAILBOX_DIR/src/jailbox" --config config/runtime.conf --no-editor <<< yes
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
    local initial_port
    if [[ "$stage" = debian ]]; then
        initial_port=$(check_ssh_port_agreement "$ssh_cfg" "$ctr") || {
            fail 'fresh launch port disagrees across publication, SSH files and stored state'
            return 1
        }
    fi
    assert_status "$project_dir" running
    local forward_port
    forward_port=$(stage_forward_port "$stage")

    # Shell and tools
    assert_ssh "$ssh_cfg" "$ctr" "login shell is executable" \
        "shell=\$(grep -m1 '^jailbox:' /etc/passwd | cut -d: -f7); test -x \"\$shell\""
    assert_ssh "$ssh_cfg" "$ctr" "bash available" "command -v bash >/dev/null"
    # shellcheck disable=SC2016 # Resolve Git inside the SSH session.
    assert_ssh "$ssh_cfg" "$ctr" "direct mount uses image Git without host wrappers or relay socket" \
        'test ! -e /run/jailbox-forward.sock && test ! -e /run/jailbox-sshd/host-commands && test "$(command -v git)" -ef "$(cat /usr/local/lib/jailbox/image-git-path)" && git --version >/dev/null'
    if [[ -e "${ssh_cfg%/*/*}/forwarding" ]]; then fail 'direct mount started a relay service'; fi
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
    # shellcheck disable=SC2016 # Expand in the sandbox.
    # shellcheck disable=SC2016 # Resolve Git inside the SSH session.
    assert_ssh "$ssh_cfg" "$ctr" "direct mount leaves the home alone and exposes local Git settings" \
        'test ! -e "$HOME/.gitconfig" && cd /home/jailbox/project && test "$(git config user.name)" = "Local Fixture" && test "$(git config user.email)" = local@example.invalid'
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
        local previous_managed_id creation flag
        creation=$(podman container inspect "$ctr" --format '{{range .Config.CreateCommand}}{{println .}}{{end}}') || return 1
        for flag in run -d --read-only --cap-drop=ALL --security-opt=no-new-privileges --http-proxy=false \
            "$generation_dir/server:/run/jailbox-sshd:ro,Z" "$generation_dir/path-policy:/run/jailbox:ro,Z"; do
            grep -Fxq -- "$flag" <<< "$creation" || { fail "missing launch argument $flag"; return 1; }
        done
        pass 'live development container uses the hardened launch arguments'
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
    if [[ "$stage" = debian ]]; then
        assert_eq 'resume preserves port and its SSH configuration' "$initial_port" "$(check_ssh_port_agreement "$ssh_cfg" "$ctr")"
    fi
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
    # The stored SSH port survives stop.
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
    local -a launch_command=("$JAILBOX_DIR/src/jailbox" --config config/runtime.conf)
    if [[ "$stage" = debian ]]; then
        local port_record="${generation_dir%/*}/ssh-port"
        assert_eq 'stop retains the stored SSH port' "$initial_port" "$(cat "$port_record")"
        launch_command=(python3 "$JAILBOX_DIR/tests/fixtures/hold-loopback-port.py" "$port_record" "${launch_command[@]}")
    fi
    if relaunch_output=$( (
        cd "$project_dir" || exit 1
        PATH="$stub_dir:$PATH" "${launch_command[@]}"
    ) 2>&1); then
        printf '%s\n' "$relaunch_output"
        pass "bare launch completes through the editor stub"
    else
        fail "bare launch through the editor stub failed: $relaunch_output"
        return 1
    fi
    # shellcheck disable=SC2016  # Expanded by the remote shell.
    assert_ssh "$ssh_cfg" "$ctr" "home content survives stop and relaunch" 'test "$(cat "$HOME/retention-marker")" = retained'
    if [[ "$stage" = debian ]]; then
        local new_port held_port
        new_port=$(check_ssh_port_agreement "$ssh_cfg" "$ctr") || {
            fail 'replacement port disagrees across publication, SSH files and stored state'
            return 1
        }
        held_port=${relaunch_output%%$'\n'*}
        held_port=${held_port#"Busy-port fixture holds SSH port "}
        if [[ ! "$held_port" =~ ^[0-9]+$ ]]; then
            fail 'busy-port fixture did not report the held port'
            return 1
        fi
        if [[ "$new_port" = "$held_port" ]] ||
            ! grep -Fxq "Note: local SSH port $held_port is in use; using $new_port instead." <<< "$relaunch_output"; then
            fail 'fresh launch did not report replacing the held port'
            return 1
        fi
        pass 'fresh launch replaces a bound port and updates its SSH configuration'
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
    if [[ "$stage" = debian ]]; then
        test_phase_begin podman-comparison || return 1
        local probe_name="$ctr-inspect"
        ledger_record container "$probe_name" || return 1
        (cd "$project_dir" && python3 "$JAILBOX_DIR/tests/lib/podman_comparison.py" "$ctr" "$probe_name") || return 1
    fi
    if [[ "$stage" = egress ]]; then
        test_phase_begin home-setup || return 1
        if assert_home_setup "$project_dir" "$ctr" "$dev_image" "$log_dir/$stage.home-setup"; then
            pass 'file and machine home setup ran with restricted access and exact SSH input'
        else
            fail 'home setup under sandbox restrictions'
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
    printf 'DEV_IMAGE=%s\nGIT_RELAY=off\nEPHEMERAL_HOME=false\nHOME_SETUP_SCRIPT=setup-home.sh\nSETUP_INPUT_SCRIPT=setup-input.sh\nEGRESS_ALLOW=example.com\n' "$image" > setup.conf || return 1
    local key
    for key in "${!JAILBOX_CONFIG_@}"; do unset "$key"; done
    export JAILBOX_TEST_SETUP_HOST_SESSION=host-only
    # shellcheck disable=SC2030,SC2031 # Each subshell owns its fixture policy.
    export JAILBOX_CONFIG_GIT_RELAY=off
    for mode in file machine; do
        case "$mode" in
            file)
                "$JAILBOX_DIR/src/jailbox" --config setup.conf --no-editor <<< yes > "$log.$mode" 2>&1 || status=$?
                ;;
            machine)
                mkdir -p mask-parent/hidden .git/info || return 1
                chmod 755 mask-parent mask-parent/hidden || return 1
                printf '/mask-parent/hidden/\n/moved-parent/hidden/\n' >> .git/info/exclude || return 1
                printf private > mask-parent/hidden/marker || return 1
                export JAILBOX_CONFIG_HIDDEN_PATHS_0=mask-parent/hidden
                JAILBOX_CONFIG_DEV_IMAGE="$image" JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com \
                    JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=setup-input.sh \
                    "$JAILBOX_DIR/src/jailcore" up > "$log.$mode" 2>&1 || status=$?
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
                "$JAILBOX_DIR/src/jailcore" connection-info > "$log.connection" || return 1
            # The mask must follow a writable parent renamed inside the sandbox.
            podman exec -w /home/jailbox/project "$prefix" /bin/bash -c '
                mv mask-parent moved-parent && test -d moved-parent/hidden &&
                test ! -e moved-parent/hidden/marker' || return 1
            [[ $(cat moved-parent/hidden/marker) = private ]] || return 1
        fi
        if [[ "$mode" = file ]]; then
            "$JAILBOX_DIR/src/jailcore" reset || return 1
            [[ $("$JAILBOX_DIR/src/jailbox" status) = absent ]] || return 1
        else
            "$JAILBOX_DIR/src/jailbox" stop || return 1
        fi
    done
)

# Exercise ephemeral generations and image cleanup across wrapper distributions.
# All names are the stage's already-ledgered exact project names.
assert_home_lifecycle() {
    local project="$1" prefix="$2" dev_image="$3" home
    home="$prefix-home"

    # Constructed home metadata and recovery now run in the shared lifecycle
    # matrix. Keep generation resume coverage across wrapper distributions.
    (cd "$project" && "$JAILBOX_DIR/src/jailcore" --clean) >/dev/null 2>&1 || {
        fail "clean before ephemeral launch"; return 1;
    }
    assert_status "$project" absent

    # Build a derived dev image so clean must remove its wrapper child first.
    # A derived tag suffices to exercise cleanup ordering; avoid a filesystem
    # change that would force another full wrapper package installation.
    printf 'FROM %s\n' "$dev_image" > "$project/Containerfile.home"
    if (cd "$project" && JAILBOX_CONFIG_DEV_CONTAINERFILE=Containerfile.home \
        JAILBOX_CONFIG_EPHEMERAL_HOME=true "$JAILBOX_DIR/src/jailcore" up); then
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
            JAILBOX_CONFIG_EPHEMERAL_HOME=true "$JAILBOX_DIR/src/jailcore" up); then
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
    (cd "$project" && "$JAILBOX_DIR/src/jailcore" --clean) >/dev/null 2>&1 || {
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
