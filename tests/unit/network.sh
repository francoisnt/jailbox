#!/bin/bash
# Unit tests for host/core/resources/network.sh helpers.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$SCRIPT_DIR/../.." && pwd)"

# shellcheck source=tests/lib/core.sh
source "$JAILBOX_DIR/tests/lib/core.sh" "$JAILBOX_DIR/src"

PASSED=0
FAILED=0

pass() { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail() { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

main() {
    (
        fixture=$(mktemp -d)
        trap 'rm -rf "$fixture"' EXIT
        die() { echo "$*" >&2; exit 1; }
        assert_config_digest_ready() { :; }

        CONFIG_DIGEST_LABEL_ARGS=(--label test)
        OBSERVED_RESOURCES=() LAUNCH_ATTEMPTED_RESOURCES=() LAUNCH_ATTEMPTED_HOST_PATHS=()
        NETWORK_NAME=test-net PROXY_NAME=test-proxy PROXY_IMAGE=test-image
        PROJECT_HASH=abcdef123456 OBSERVED_PROXY_STATE=absent
        SSH_DIR=$fixture/state
        SCRIPT_DIR=$JAILBOX_DIR/src
        export fixture fault
        export PATH="$fixture:$PATH"
        # shellcheck disable=SC2329 # Exported to the Podman executable below.
        podman() {
            printf '%s\n' "$*" >> "$fixture/calls"
            case "$fault:$*" in
                plain:'network create '*|internal:'network create --internal '*|external:'network create --label '*|inspect:'network inspect '*|run:'run '*|start:'start '*) return 42 ;;
                partial:'network inspect '*) printf '[{"Name":"test-net-internal","Subnets":[{"Subnet":"10.240.1.0/24"}]}]\n'; return 42 ;;
                retry:'network create --internal '*) [[ $(grep -c '^network create --internal ' "$fixture/calls") -gt 2 ]] || return 42 ;;
            esac
            [[ "$1 $2" != 'network inspect' ]] || printf '[{"Name":"test-net-internal","Subnets":[{"Subnet":"10.240.1.0/24"}]}]\n'
        }
        export -f podman
        printf '#!%s\npodman "$@"\n' "$BASH" > "$fixture/podman"
        chmod 755 "$fixture/podman"
        core_tool() {
            case "$fault:$2" in
                mkdir:state-create|policy:proxy-files) return 42 ;;
            esac
            "$SCRIPT_DIR/libexec/jailbox-core" dev "$@"
        }
        for fault in plain internal external inspect partial mkdir policy run start; do
            : > "$fixture/calls"
            initialize_network_state
            OBSERVED_RESOURCES=() LAUNCH_ATTEMPTED_RESOURCES=()
            EGRESS_ALLOW=(example.com)
            [[ "$fault" != plain ]] || EGRESS_ALLOW=()
            OBSERVED_PROXY_STATE=absent
            [[ "$fault" != start ]] || OBSERVED_PROXY_STATE=stopped
            # Exhausted subnet retries intentionally die; inspect this case in
            # a child while retaining shared rollback tracking for other cases.
            if [[ "$fault" == internal ]]; then
                if (configure_network); then exit 1; fi
                [[ $(wc -l < "$fixture/calls") -eq 20 ]]
                continue
            fi
            if configure_network 2> "$fixture/error"; then echo "Accepted network failure: $fault" >&2; exit 1; fi
            case "$fault" in
                inspect|partial) grep -Fq 'could not determine subnet of internal network test-net-internal' "$fixture/error" ;;
            esac
            [[ -z "${NETWORK_STATE[selected_network]}" ]]
            case "$fault" in
                plain|external) [[ "${LAUNCH_ATTEMPTED_RESOURCES[*]}" == *network:test-net* ]] ;;
                run) [[ "${LAUNCH_ATTEMPTED_RESOURCES[*]}" == *container:test-proxy* ]] ;;
            esac
            case "$fault" in
                run|start) ;;
                *) if grep -Eq '^(run|start) ' "$fixture/calls"; then exit 1; fi ;;
            esac
        done
        fault=retry OBSERVED_PROXY_STATE=absent
        : > "$fixture/calls"
        OBSERVED_RESOURCES=() LAUNCH_ATTEMPTED_RESOURCES=()
        initialize_network_state
        if configure_network > /dev/null; then
            [[ $(grep -c '^network create --internal ' "$fixture/calls") == 3 && "${NETWORK_STATE[selected_network]}" == test-net-internal ]]
        else
            exit 1
        fi
        fault=reuse OBSERVED_PROXY_STATE=running
        OBSERVED_RESOURCES=(network:test-net-internal network:test-net-external)
        LAUNCH_ATTEMPTED_RESOURCES=()
        : > "$fixture/calls"
        if configure_network > /dev/null; then
            [[ -z "${LAUNCH_ATTEMPTED_RESOURCES[*]-}" ]]
            if grep -Eq '^(network create|run|start)' "$fixture/calls"; then exit 1; fi
        else
            exit 1
        fi
    )
    pass 'conditional network setup stops at required failures and retains attempted creations'
    echo "network tests"
    echo ""

    NETWORK_STATE[selected_network]=stale
    NETWORK_STATE[proxy_url]=stale
    initialize_network_state
    [[ -z "${NETWORK_STATE[selected_network]}${NETWORK_STATE[proxy_url]}" ]] || fail 'network state survived initialization'
    OBSERVED_RESOURCES=(network:test-net)
    NETWORK_NAME=test-net
    EGRESS_ALLOW=()
    assert_config_digest_ready() { :; }
    # shellcheck disable=SC2034 # An inherited editor selection cannot opt into filtering.
    for EDITOR_BIN in '' /usr/bin/codium /usr/bin/code; do
        NETWORK_STATE[proxy_url]=stale
        configure_network
        [[ "${NETWORK_STATE[selected_network]}" = test-net && -z "${NETWORK_STATE[proxy_url]}" ]]
    done
    echo ""
    if [[ "$FAILED" -eq 0 ]]; then
        echo "network tests: $PASSED passed"
    else
        echo "network tests: $PASSED passed, $FAILED failed"
        exit 1
    fi
}

main "$@"
