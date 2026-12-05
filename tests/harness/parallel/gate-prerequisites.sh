#!/bin/bash
# Every gate must reject missing prerequisites before starting its suites.
# shellcheck disable=SC2329 # Stubs are invoked by the extracted prerequisite function.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
# shellcheck source=tests/lib/gates.sh
source "$ROOT/tests/lib/gates.sh"
sed -n '/^require_gate_prerequisites() {/,/^}/p' "$ROOT/tests/run" > "$tmp/preflight.sh"
# shellcheck disable=SC1091
source "$tmp/preflight.sh"
declare -F require_gate_prerequisites >/dev/null
[[ ${ALL_GATES[*]} = *' relay' ]] || fail 'relay must be the last gate'
for selected in dev "${ALL_GATES[@]}"; do
    for missing in python3 go; do
        status=0
        (
            die() { printf 'Error: %s\n' "$*" >&2; exit 1; }
            gate_selected() { [[ "$1" = "$selected" ]]; }
            command() {
                [[ "$*" != "-v $missing" ]] || return 1
            }
            require_gate_prerequisites
        ) > "$tmp/out" 2> "$tmp/err" || status=$?
        [[ "$status" = 1 && ! -s "$tmp/out" ]] || fail "$selected accepted missing $missing"
        grep -Fq "Error: $missing is required for test gates" "$tmp/err" || fail "$selected missed early $missing preflight"
    done
done
for missing in shellcheck git ruff; do
    if (
        die() { printf 'Error: %s\n' "$*" >&2; exit 1; }
        gate_selected() { [[ "$1" = dev ]]; }
        command() {
            [[ "$*" != "-v $missing" ]] || return 1
            builtin command "$@"
        }
        require_gate_prerequisites
    ) > "$tmp/out" 2> "$tmp/err"; then fail "dev accepted missing $missing"; fi
    grep -Fq "$missing is required" "$tmp/err"
done
# The lint gate refuses to start without ShellCheck.
if (
    die() { printf 'Error: %s\n' "$*" >&2; exit 1; }
    gate_selected() { [[ "$1" = lint ]]; }
    command() {
        [[ "$*" != '-v shellcheck' ]] || return 1
        builtin command "$@"
    }
    require_gate_prerequisites
) > "$tmp/out" 2> "$tmp/err"; then fail 'lint accepted missing shellcheck'; fi
grep -Fxq 'Error: shellcheck is required for the lint gate' "$tmp/err"
# The lint gate refuses to start without Ruff.
if (
    die() { printf 'Error: %s\n' "$*" >&2; exit 1; }
    gate_selected() { [[ "$1" = lint ]]; }
    command() {
        [[ "$*" != '-v ruff' ]] || return 1
        builtin command "$@"
    }
    require_gate_prerequisites
) > "$tmp/out" 2> "$tmp/err"; then fail 'lint accepted missing ruff'; fi
grep -Fxq 'Error: ruff is required for the lint gate' "$tmp/err"
printf 'PASS: development checks and all gates check Python and Go before gate-specific prerequisites\n'

# Model a host with only the relay prerequisites, independent of the tools on
# the portable test host (which may be macOS or lack Podman).
relay_preflight() (
    die() { printf 'Error: %s\n' "$*" >&2; exit 1; }
    gate_selected() { [[ "$1" = relay ]]; }
    uname() { printf '%s\n' "${fixture_host_os:-Linux}"; return "${uname_status:-0}"; }
    git() { printf '%s\n' "${git_version:-git version 2.34.0}"; return "${git_status:-0}"; }
    command() {
        [[ "$*" != "-v ${missing:-}" ]] || return 1
        case "$*" in
            '-v python3'|'-v go'|'-v podman'|'-v git'|'-v ssh'|'-v ssh-agent'|'-v ssh-add'|'-v ssh-keygen'|'-v openssl') return 0 ;;
            *) return 1 ;;
        esac
    }
    require_gate_prerequisites
)
missing='' relay_preflight
for missing in podman git ssh ssh-agent ssh-add ssh-keygen openssl; do
    if relay_preflight > "$tmp/out" 2> "$tmp/err"; then fail "relay accepted missing $missing"; fi
    grep -Fxq "Error: $missing is required for the relay gate" "$tmp/err"
done
unset missing
if fixture_host_os=Darwin relay_preflight > "$tmp/out" 2> "$tmp/err"; then fail 'relay accepted non-Linux host'; fi
grep -Fxq 'Error: Linux is required for the relay gate' "$tmp/err"
if uname_status=42 relay_preflight > "$tmp/out" 2> "$tmp/err"; then fail 'relay accepted a failed OS probe'; fi
grep -Fxq 'Error: could not determine host OS for the relay gate' "$tmp/err"
for git_version in 'git version 2.33.9' 'git version 1.99.9' 'unknown version'; do
    if relay_preflight > "$tmp/out" 2> "$tmp/err"; then fail "relay accepted $git_version"; fi
    grep -Fxq 'Error: host Git 2.34 or newer is required for the relay gate' "$tmp/err"
done
for git_version in 'git version 2.34' 'git version 2.34.0' 'git version 3.0.0' 'git version 2.39.5 (Apple Git-154)'; do
    relay_preflight || fail "relay rejected $git_version"
done
if git_status=42 relay_preflight > "$tmp/out" 2> "$tmp/err"; then fail 'relay accepted a failed Git version probe'; fi
grep -Fxq 'Error: could not determine host Git version for the relay gate' "$tmp/err"
printf 'PASS: relay checks its Linux, tool and host Git requirements without server or editor dependencies\n'
