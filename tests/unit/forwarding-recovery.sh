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
    for policy in internal current previous; do
        for fixture_probe in 0 1 2; do
            expected=refuse
            if [[ "$container" = running && "$fixture_probe" = 0 ]] ||
                [[ "$container" = absent && "$fixture_probe" = 1 ]]; then
                expected=reuse
            elif [[ "$container" = stopped && "$policy" = internal && "$fixture_probe" = 0 ]]; then
                expected=recover
            fi
            actual=$(
                (
                    OBSERVED_DEV_STATE=$container
                    HOST_COMMAND_POLICY=''
                    [[ "$policy" != current ]] || HOST_COMMAND_POLICY='host-policy'
                    GIT_RELAY_ACTIVE=true GIT_RELAY_GIT=/usr/bin/git
                    SSH_DIR="$fixture/state" PROJECT_DIR="$fixture/project"
                    FORWARD_POLICY_DIGEST=fixture FORWARD_RECOVERY=false FORWARD_RECOVERY_TYPES=''
                    forwarding_state_present() { return "$fixture_probe"; }
                    require_forwarding_health() { return 0; }
                    refuse_sandbox() { printf 'refuse\n'; exit 0; }
                    core_tool() {
                        [[ "$1" = recovery-plan ]] || fail 'eligibility mutated forwarding state'
                        [[ "$policy" != previous ]] || return 1
                        printf 'R\n'
                    }
                    if validate_forwarding_reuse; then
                        if [[ "$FORWARD_RECOVERY" = true ]]; then
                            [[ "$FORWARD_RECOVERY_TYPES" = R ]] || fail 'missing recovery drain'
                            printf 'recover\n'
                        else
                            printf 'reuse\n'
                        fi
                    else
                        printf 'refuse\n'
                    fi
                )
            )
            [[ "$actual" = "$expected" ]] || fail "$container/$policy/$fixture_probe: got $actual, want $expected"
        done
    done
done

(
    OBSERVED_DEV_STATE=running HOST_COMMAND_POLICY='' GIT_RELAY_ACTIVE=true
    forwarding_state_present() { return 0; }
    require_forwarding_health() { return 1; }
    refuse_sandbox() { exit 1; }
    if validate_forwarding_reuse; then fail 'running unhealthy service accepted'; fi
) || status=$?
[[ ${status:-0} = 1 ]] || fail 'running unhealthy service did not refuse'

# Failed drains stop the sequence before replacement state can be published.
(
    FORWARD_RECOVERY=true FORWARD_RECOVERY_TYPES=R SSH_DIR="$fixture/state"
    core_tool() {
        printf '%s\n' "$1" >> "$fixture/actions"
        [[ "$1" != drain ]]
    }
    if recover_forwarding; then fail 'failed drain accepted'; fi
    cmp -s "$fixture/actions" <(printf 'retire\ndrain\n') || fail 'incorrect recovery order after failed drain'
)
printf 'PASS: forwarding recovery eligibility and failed drain sequencing\n'

# Relay-only proof can join the session batch. A configured lookup must finish
# both SSH contexts and the independent Podman lookup before session validation.
(
    check_names=''
    digest=$(printf '%064d' 1)
    forwarding_container_identity() { printf '%s\n' "$digest"; }
    is_config_digest_value() { [[ "$1" = "$digest" ]]; }
    core_tool() {
        case "$1" in
            check) printf '%s %s\n' "$digest" "$digest" ;;
            names) printf '%s' "$check_names" ;;
            readiness) printf 'SSH %s\n' "${*:4}" >> "$fixture/batches"; printf 'ok\n' ;;
            forwarding-lookup-script) printf 'check-lookup' ;;
            *) fail "unexpected helper $1" ;;
        esac
    }
    podman() { printf 'Podman %s\n' "$*" >> "$fixture/batches"; }
    CONTAINER_NAME=fixture
    require_forwarding_health defer-proof
    [[ "${FORWARD_PENDING_PROOF[*]}" = "proof 2 $digest $digest" && ! -e "$fixture/batches" ]]
    require_forwarding_health
    grep -Fxq "SSH proof 2 $digest $digest" "$fixture/batches"
    : > "$fixture/batches"
    FORWARD_PENDING_PROOF=()
    check_names=git
    require_forwarding_health defer-proof
    [[ -z ${FORWARD_PENDING_PROOF[*]-} ]]
    cmp -s "$fixture/batches" <(printf '%s\n' \
        "SSH proof 2 $digest $digest lookup 1 git login-lookup 1 git" \
        'Podman exec fixture /bin/bash -c check-lookup bash git') || fail 'forwarding lookup did not preserve its Podman boundary'
)
printf 'PASS: only relay-only proof defers to session validation\n'
