#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)

# Exercise the public CLI with a deterministic engine and a socket-backed SSH
# double. The runtime gate covers OpenSSH and the actual container bind mounts.
# shellcheck source=tests/lib/convergence-fixture.sh
source "$ROOT/tests/lib/convergence-fixture.sh"
export CONVERGENCE_FORWARD_ROOT="$ROOT"
state="${GENERATION%/*}/forwarding"
cleanup_forwarding_fixture() {
    if [[ -d "$state" ]]; then
        chmod 700 "$state"
        launch stop >/dev/null || true
    fi
    rm -rf -- "$FIXTURE"
}
trap cleanup_forwarding_fixture EXIT
git -C "$FIXTURE/project" init -q -b main
git -C "$FIXTURE/project" commit -qm baseline --allow-empty
export JAILBOX_CONFIG_GIT_RELAY=off
expect_success
[[ ! -e "$state" && ! -e "$GENERATION/server/host-commands" ]]
launch stop

export JAILBOX_CONFIG_GIT_RELAY=hold
expect_success
[[ -S "$state/requests.sock" ]]
before=$(snapshot)
expect_success
[[ "$before" = "$(snapshot)" ]]
launch stop

for recovery in stop --clean; do
    expect_success
    podman rm -f "$PREFIX"
    launch status
    chmod 000 "$state"
    if launch "$recovery" > "$FIXTURE/output" 2>&1; then
        chmod 700 "$state"
        echo 'recovery accepted an unobservable forwarding directory' >&2
        exit 1
    fi
    chmod 700 "$state"
    grep -Fq 'forwarding state' "$FIXTURE/output"
    podman network exists "$PREFIX-net"
    [[ -d "$GENERATION" && -d "$state" ]]
    launch "$recovery"
    [[ ! -e "$state" ]]
done
