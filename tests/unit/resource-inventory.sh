#!/bin/bash
# Group discovery without retaining inventory across calls or hiding failures.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=src/host/core/resources/container.sh
source "$ROOT/src/host/core/resources/container.sh"
# shellcheck source=src/host/core/commands/status.sh
source "$ROOT/src/host/core/commands/status.sh"
# shellcheck source=src/host/core/resources/inventory.sh
source "$ROOT/src/host/core/resources/inventory.sh"
# shellcheck source=src/host/core/resources/home.sh
source "$ROOT/src/host/core/resources/home.sh"
# shellcheck source=src/host/core/commands/stop.sh
source "$ROOT/src/host/core/commands/stop.sh"
# shellcheck source=src/host/core/resources/runtime-files.sh
source "$ROOT/src/host/core/resources/runtime-files.sh"
# shellcheck source=src/host/core/commands/clean.sh
source "$ROOT/src/host/core/commands/clean.sh"
# shellcheck source=src/host/core/commands/up.sh
source "$ROOT/src/host/core/commands/up.sh"
# shellcheck source=src/host/core/checks/compatibility.sh
source "$ROOT/src/host/core/checks/compatibility.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
die() { fail "$@"; }
# Status and recovery share the same project inventory.
(
    CONTAINER_NAME=fixture PROXY_NAME=fixture-proxy NETWORK_NAME=fixture-net
    VOLUME_NAME=fixture-home
    core_tool() { shift 2; printf '%s\n' "$@"; }
    resolve_project_resources present
    printf '%s\n' "${present[@]}" > "$tmp/targets"
    expected=(container:fixture container:fixture-proxy network:fixture-net network:fixture-net-internal network:fixture-net-external volume:fixture-home)
    [[ $(cat "$tmp/targets") = "$(printf '%s\n' "${expected[@]}")" ]] || fail 'wrong project inventory or removal order'
    require_command() { :; }
    initialize_project_names() { :; }
    run_status > "$tmp/status-targets"
    cmp -s "$tmp/targets" "$tmp/status-targets" || fail 'status and recovery inventories differ'
    core_tool() { :; }
    resolve_project_resources present
    [[ ${#present[@]} -eq 0 ]] || fail 'empty inventory must clear all previous targets'
)
# Direct recovery preserves the persistent home and setup record.
(
    VOLUME_NAME=fixture-home
    resolve_project_resources() { present=(volume:fixture-home); }
    home_retention_policy() {
        [[ "$1" = "$VOLUME_NAME" ]] || fail 'stop inspected the wrong home'
        printf 'false\n'
    }
    retire_forwarding() { :; }
    remove_project_resources() { fail 'stop did not preserve persistent home'; }
    remove_home_setup_record() { fail 'stop removed persistent setup record'; }
    assert_ssh_state_initialized() { :; }
    ssh_generation_present() { return 1; }
    remove_ssh_generation() { fail 'stop removed an absent generation'; }
    stop_jailbox >/dev/null
)
printf 'PASS: inventory grouping preserves names, order, fresh reads and producer failures\n'
