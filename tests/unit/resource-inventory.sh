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
LIST_FAILURE=false
VOLUME_LIST_FAILURE=false
VOLUME_PROBE_FAILURE=false
podman() {
    printf '%s\n' "$*" >> "$tmp/calls"
    case "$2" in
        ls)
            if [[ "$1" = volume && "$VOLUME_LIST_FAILURE" = true ]]; then return 125; fi
            if [[ "$1" = container && "$*" != 'container ls --all --format {{.Names}}' ]]; then return 99; fi
            cat "$tmp/$1"
            [[ "$LIST_FAILURE" = false ]] || return 125 ;;
        exists)
            if [[ "$1" = volume && "$VOLUME_PROBE_FAILURE" = true ]]; then return 125; fi
            grep -Fxq -- "$3" "$tmp/$1" ;;
        *) return 99 ;;
    esac
}
for kind in container network volume image; do : > "$tmp/$kind"; done
: > "$tmp/calls"
resolve_present_resources present
[[ -z ${present[*]-} && ! -s "$tmp/calls" ]]
# Small groups keep cheaper individual probes, even for absent resources.
resolve_present_resources present network:a container:c volume:v image:i
[[ $(wc -l < "$tmp/calls") = 4 ]]
if grep -q ' ls ' "$tmp/calls"; then fail 'small groups used listings'; fi
: > "$tmp/calls"
printf 'a\nab\nxa\n' > "$tmp/network"
printf 'c\n' > "$tmp/container"
printf 'v\n' > "$tmp/volume"
# Global enumeration may fail during another project's volume removal.
VOLUME_LIST_FAILURE=true
resolve_present_resources present network:a container:c network:b volume:v volume:w
[[ ${present[*]} = 'network:a container:c volume:v' ]] || fail 'membership or input order changed'
[[ $(grep -c ' ls ' "$tmp/calls") = 1 && $(grep -c ' exists ' "$tmp/calls") = 3 ]]
VOLUME_PROBE_FAILURE=true
if (resolve_present_resources present volume:v volume:w) > "$tmp/out" 2>&1; then
    fail 'failed exact-name volume probe was accepted'
fi
VOLUME_PROBE_FAILURE=false
# Four container probes remain cheaper; five use one listing, including stopped.
: > "$tmp/calls"
resolve_present_resources present container:a container:b container:c container:d
[[ $(wc -l < "$tmp/calls") = 4 ]]
: > "$tmp/calls"
resolve_present_resources present container:a container:b container:c container:d container:e
[[ ${present[*]} = container:c && $(wc -l < "$tmp/calls") = 1 ]]
# Empty successful listings establish absence. Each call obtains fresh data.
: > "$tmp/network"
: > "$tmp/calls"
resolve_present_resources present network:a network:b
[[ -z ${present[*]-} ]]
printf 'b\n' > "$tmp/network"
resolve_present_resources present network:a network:b
[[ ${present[*]} = network:b && $(wc -l < "$tmp/calls") = 2 ]]
LIST_FAILURE=true
if (resolve_present_resources present network:a network:b) > "$tmp/out" 2>&1; then
    fail 'failed listing with plausible output was accepted'
fi
: > "$tmp/network"
if (resolve_present_resources present network:a network:b) > "$tmp/out" 2>&1; then
    fail 'failed empty listing was accepted as absence'
fi
if (resolve_present_resources present 'unknown:a') > "$tmp/out" 2>&1; then
    fail 'invalid resource type accepted'
fi
# Inventory uses the two independently supplied home names, even in maintenance.
(
    CONTAINER_NAME=fixture PROXY_NAME=fixture-proxy NETWORK_NAME=fixture-net
    VOLUME_NAME=fixture-maintenance-home NORMAL_VOLUME_NAME=fixture-home MAINTENANCE_VOLUME_NAME=fixture-maintenance-home
    resolve_present_resources() { shift; printf '%s\n' "$@"; }
    resolve_project_resources present > "$tmp/targets"
    expected=(container:fixture container:fixture-proxy network:fixture-net network:fixture-net-internal network:fixture-net-external volume:fixture-home volume:fixture-maintenance-home)
    [[ $(cat "$tmp/targets") = "$(printf '%s\n' "${expected[@]}")" ]] || fail 'wrong project inventory or removal order'
    require_command() { :; }
    initialize_project_names() { :; }
    jailbox_resource_exists() {
        printf '%s:%s\n' "$1" "$2" >> "$tmp/status-targets"
        return 1
    }
    [[ $(run_status) = absent ]]
    cmp -s "$tmp/targets" "$tmp/status-targets" || fail 'status and recovery inventories differ'
)
# Direct recovery must preserve a normal persistent home even if the
# caller previously selected maintenance mode.
(
    VOLUME_NAME=fixture-maintenance-home NORMAL_VOLUME_NAME=fixture-home MAINTENANCE_VOLUME_NAME=fixture-maintenance-home
    resolve_project_resources() { present=(volume:fixture-home volume:fixture-maintenance-home); }
    home_retention_policy() {
        [[ "$1" = "$NORMAL_VOLUME_NAME" ]] || fail 'stop inspected the selected maintenance home'
        printf 'false\n'
    }
    retire_forwarding() { :; }
    remove_project_resources() { [[ "$*" = volume:fixture-maintenance-home ]] || fail 'stop did not preserve persistent home'; }
    remove_home_setup_record() { [[ "$1" = maintenance ]] || fail 'stop removed persistent setup record'; }
    remove_ssh_generation() { :; }
    stop_jailbox >/dev/null
)
printf 'PASS: inventory grouping preserves names, order, fresh reads and producer failures\n'
