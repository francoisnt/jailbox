#!/bin/bash
# Health variants must all execute, actually damage their target property, and
# retain their recovery assertions even when a child consumes standard input.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
# shellcheck source=tests/lib/lifecycle-runtime.sh
source "$ROOT/tests/lib/lifecycle-runtime.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
FIXTURE=$tmp LOG=$tmp GENERATION="$tmp/generation" PREFIX=fixture CASE_KEY=running.up
PROJECT="$tmp/project"
mkdir "$GENERATION" "$LOG/$CASE_KEY"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
matrix_die() { fail "$@"; }
construct() {
    printf '%s\n' "$1" >> "$tmp/constructed"
    printf receipt > "$GENERATION/container-id"
    cat > /dev/null # Like a child SSH invocation, must not drain the catalog.
}
podman() {
    case "$1" in
        container)
            printf '%s\n' podman run --read-only --cap-drop=ALL --security-opt=no-new-privileges \
                --security-opt mask=/home/jailbox/project/writable-lane/hidden:/home/jailbox/project/writable-file \
                -v "$tmp/project/writable-lane:/home/jailbox/project/writable-lane:Z,rw,rprivate" \
                -v "$tmp/project/attachment-policy:/home/jailbox/project/attachment-policy:Z,ro,rprivate" fixture-image
            ;;
        rm)
            if [[ "$remove_receipt" = true ]]; then
                rm "$GENERATION/container-id"
            fi
            ;;
        run)
            [[ ! -e "$GENERATION/container-id" ]] || fail 'old container receipt survived removal'
            printf receipt > "$GENERATION/container-id"
            printf '%s\n' "$*" >> "$tmp/replays"
            ;;
        kill) printf '%s\n' "$*" >> "$tmp/signals" ;;
        *) fail 'unexpected fixture engine command' ;;
    esac
}
matrix_observe() {
    printf '%s:%s\n' "$1" "$3" >> "$tmp/observed"
    printf 'jailbox stop\n' > "$LOG/$CASE_KEY/$1.connection.stderr"
}
expect_success() { printf '%s\n' "$1" >> "$tmp/recoveries"; }
assert_marker() { [[ "$1" = keep ]] || fail 'health recovery lost persistent home'; }
# Missing and ambiguous targets must fail before a replay can be used.
for copies in 0 2; do
    options=()
    if [[ "$copies" = 2 ]]; then options=(--read-only --read-only); fi
    if python3 "$ROOT/tests/lib/health_variants.py" rootfs "$PROJECT" "$FIXTURE/socket-source" \
        "${options[@]}" fixture-image > "$tmp/args" 2> "$tmp/error"; then
        fail "accepted $copies rootfs targets"
    fi
    grep -Fq 'rootfs needs one matching production option' "$tmp/error"
    [[ ! -s "$tmp/args" ]] || fail 'failed change emitted replay arguments'
done
for remove_receipt in false true; do
    rm -f "$tmp/constructed" "$tmp/observed" "$tmp/recoveries" "$tmp/replays" "$tmp/signals"
    : > "$LOG/$CASE_KEY/health-times"
    observe_health_variants < /dev/null
    awk -F'|' '
        $3 !~ /^[0-9]+([.,][0-9]+)?$/ { exit 1 }
        { phases[$1] = phases[$1] " " $2 }
        END {
            for (name in phases) {
                wanted = " setup damage observe"
                if (name != "upstream") wanted = wanted " stop relaunch verify"
                if (phases[name] != wanted " end") exit 1
                count++
            }
            if (count != 13) exit 1
        }
    ' "$LOG/$CASE_KEY/health-times" || fail 'missing or misplaced health timings'
    [[ $(wc -l < "$tmp/constructed") = 13 && $(wc -l < "$tmp/observed") = 25 ]] || fail 'health variants or recovery observations were skipped'
    [[ $(wc -l < "$tmp/recoveries") = 24 ]] || fail 'health recovery not executed'
    [[ $(wc -l < "$tmp/replays") = 10 && $(wc -l < "$tmp/signals") = 2 ]] || fail 'health damage not applied'
    grep -q -- '--read-only=false' "$tmp/replays"
    grep -q -- '--cap-drop=CHOWN' "$tmp/replays"
    grep -q -- 'attachment-policy:Z,rw,rprivate' "$tmp/replays"
    grep -q -- '/run/podman/podman.sock:ro,Z' "$tmp/replays"
    [[ $(grep -c -- '--security-opt=no-new-privileges' "$tmp/replays") = 9 ]] || fail 'privileges variant did not remove no-new-privileges'
    grep -q 'writable-lane:Z,ro,rprivate' "$tmp/replays"
    grep -q 'writable-lane/protected/extra:Z,rw,rprivate' "$tmp/replays"
    grep -q 'mask=/proc/kcore' "$tmp/replays"
    grep -q 'hidden/data:Z,rw,rprivate' "$tmp/replays"
    grep -q 'writable-file:ro,Z,rprivate' "$tmp/replays"
    grep -Fxq 'health-upstream:allow' "$tmp/observed"
done
printf 'PASS: all thirteen health variants alter their target and execute their assertions\n'
