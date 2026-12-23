#!/bin/bash
# Production resource observations have independent fixture expectations.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
SCRIPT_DIR=$ROOT/src
# shellcheck source=src/public-api.sh
source "$SCRIPT_DIR/public-api.sh"
# shellcheck source=src/host/api-support.sh
source "$SCRIPT_DIR/host/api-support.sh"
initialize_public_api_lookups
# Loading definitions must not inspect or mutate resources.
# shellcheck disable=SC2329 # Guard against effects while sourcing definitions.
podman() { printf 'unexpected engine call during loading\n' >&2; exit 99; }
# shellcheck source=src/host/core/entry.sh
source "$SCRIPT_DIR/host/core/entry.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
expect() {
    local expected="$1" actual
    shift
    actual=$("$@") || fail 'observation failed'
    [[ "$actual" = "$expected" ]] || fail "expected $expected, got $actual"
}
reject() {
    if ("$@") > "$tmp/out" 2> "$tmp/err"; then fail 'accepted invalid observation'; fi
    [[ ! -s "$tmp/out" && -s "$tmp/err" ]] || fail 'failure published a classification or lost its reason'
}
# The lifecycle detector preserves engine states; unsupported states refuse.
OBSERVED_RESOURCES=(container:fixture)
refuse_sandbox() { printf 'refused: %s\n' "$*" >&2; return 1; }
RESOURCE_STATE[container:fixture]=usable:running
expect running inspect_container_lifecycle_state fixture
RESOURCE_STATE[container:fixture]=unsupported:paused
reject inspect_container_lifecycle_state fixture
unset 'RESOURCE_STATE[container:fixture]'
reject inspect_container_lifecycle_state fixture
OBSERVED_RESOURCES=()
expect absent inspect_container_lifecycle_state fixture
(
    VOLUME_NAME=fixture-home SSH_DIR="$tmp" EPHEMERAL_HOME=true
    RESOURCE_STATUS[volume:$VOLUME_NAME]=present
    RESOURCE_DETAIL[volume:$VOLUME_NAME]=true
    RESOURCE_STATE[volume:$VOLUME_NAME]=plain
    CONTAINER_NAME=fixture
    RESOURCE_STATUS[container:$CONTAINER_NAME]=failed
    reject require_compatible_home
    grep -Fq "could not determine whether container 'fixture' exists with Podman" "$tmp/err"
    if grep -q orphaned "$tmp/err"; then fail 'failed container inspection was treated as absence'; fi
    RESOURCE_STATUS[container:$CONTAINER_NAME]=absent
    reject require_compatible_home
    grep -Fq "Repeat your original launch" "$tmp/err" || fail 'orphaned home omitted launch guidance'
)
printf 'PASS: independent resource states, observation errors, conditional calls\n'
