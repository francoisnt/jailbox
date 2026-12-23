#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

# Compatibility is checked before this decision. Model healthy running reuse
# separately from recovery of a stopped container.
for container in running stopped absent; do
    for manifest in valid incompatible; do
        for fixture_probe in 0 1 2; do
            expected=refuse
            if [[ "$container" = running && "$fixture_probe" = 0 ]] ||
                [[ "$container" = absent && "$fixture_probe" = 1 ]]; then
                expected=reuse
            elif [[ "$container" = stopped && "$manifest" = valid && "$fixture_probe" = 0 ]]; then
                expected=recover
            fi
            actual=$(
                (
                    OBSERVED_DEV_STATE=$container
                    GIT_RELAY_ACTIVE=true GIT_RELAY_GIT=/usr/bin/git
                    SSH_DIR="$fixture/state" PROJECT_DIR="$fixture/project"
                    mkdir -p "$SSH_DIR"
                    rm -f "$SSH_DIR/forwarding"
                    case "$fixture_probe" in
                        0) touch "$SSH_DIR/forwarding" ;;
                        2) SSH_DIR="$SSH_DIR/invalid"; touch "$SSH_DIR" ;;
                    esac
                    require_forwarding_health() { return 0; }
                    refuse_sandbox() { printf 'refuse\n'; exit 0; }
                    core_tool() {
                        if [[ "$1" = resource ]]; then "$ROOT/src/libexec/jailbox-core" dev "$@" 2>/dev/null; return $?; fi
                        [[ "$1" = recovery-plan ]] || fail 'eligibility mutated forwarding state'
                        [[ "$manifest" != incompatible ]] || return 1
                    }
                    if validate_forwarding_reuse; then
                        if [[ "$FORWARD_RECOVERY" = true ]]; then
                            printf 'recover\n'
                        else
                            printf 'reuse\n'
                        fi
                    else
                        printf 'refuse\n'
                    fi
                )
            )
            [[ "$actual" = "$expected" ]] || fail "$container/$manifest/$fixture_probe: got $actual, want $expected"
        done
    done
done

(
    OBSERVED_DEV_STATE=running GIT_RELAY_ACTIVE=true
    SSH_DIR="$fixture/state"
    touch "$SSH_DIR/forwarding"
    require_forwarding_health() { return 1; }
    refuse_sandbox() { exit 1; }
    if validate_forwarding_reuse; then fail 'running unhealthy service accepted'; fi
) || status=$?
[[ ${status:-0} = 1 ]] || fail 'running unhealthy service did not refuse'

# Failed drains stop the sequence before replacement state can be published.
(
    FORWARD_RECOVERY=true SSH_DIR="$fixture/state"
    core_tool() {
        printf '%s\n' "$1" >> "$fixture/actions"
        [[ "$1" != git-quiesce ]]
    }
    if recover_forwarding; then fail 'failed drain accepted'; fi
    cmp -s "$fixture/actions" <(printf 'retire\ngit-quiesce\n') || fail 'incorrect recovery order after failed drain'
)
printf 'PASS: forwarding recovery eligibility and failed drain sequencing\n'

(
    digest=$(printf '%064d' 1)
    forwarding_container_identity() { printf '%s\n' "$digest"; }
    is_config_digest_value() { [[ "$1" = "$digest" ]]; }
    core_tool() {
        case "$1" in
            check) printf '%s %s\n' "$digest" "$digest" ;;
            readiness) printf 'SSH %s\n' "${*:4}" >> "$fixture/batches"; printf 'ok\n' ;;
            *) fail "unexpected helper $1" ;;
        esac
    }
    CONTAINER_NAME=fixture
    require_forwarding_health defer-proof
    [[ "${FORWARD_PENDING_PROOF[*]}" = "proof 2 $digest $digest" && ! -e "$fixture/batches" ]]
    require_forwarding_health
    grep -Fxq "SSH proof 2 $digest $digest" "$fixture/batches"
)
printf 'PASS: relay proof defers to session validation\n'
