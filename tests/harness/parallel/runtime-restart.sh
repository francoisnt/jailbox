#!/bin/bash
# A bind-release race can recover; unrelated errors and lasting conflicts fail.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
# shellcheck source=tests/integration/runtime-security.sh
source "$ROOT/tests/integration/runtime-security.sh"
FIXTURE=$(mktemp -d)
trap 'rm -rf "$FIXTURE"' EXIT
printf 'Port 22231\n' > "$FIXTURE/config"
fail() { printf 'FAIL: %s\n' "$*"; }
sleep() { :; }
podman() {
    local attempts
    attempts=$(cat "$FIXTURE/attempts")
    attempts=$((attempts + 1))
    printf '%s\n' "$attempts" > "$FIXTURE/attempts"
    case "$CASE" in
        transient) [[ "$attempts" -le 2 ]] || return 0 ;;
        unrelated) echo 'container storage is unavailable' >&2; return 125 ;;
        other_port) echo 'pasta failed: Failed to bind port 22232 (Address already in use)' >&2; return 125 ;;
    esac
    echo 'pasta failed with exit code 1: Failed to bind port 22231 (Address already in use)' >&2
    return 125
}
for CASE in transient persistent unrelated other_port; do
    echo 0 > "$FIXTURE/attempts"
    status=0
    start_runtime_fixture test-container "$FIXTURE/config" > "$FIXTURE/output" 2>&1 || status=$?
    attempts=$(cat "$FIXTURE/attempts")
    case "$CASE" in
        transient) [[ "$status" = 0 && "$attempts" = 3 ]] ;;
        persistent) [[ "$status" = 1 && "$attempts" = 10 ]] ;;
        *) [[ "$status" = 1 && "$attempts" = 1 ]] ;;
    esac
    if [[ "$status" != 0 ]]; then grep -q 'FAIL: could not restart fixture' "$FIXTURE/output"; fi
    echo "PASS: runtime restart $CASE"
done

# Run the mount planner with a recording engine. The SSH shim invokes an
# external podman, so give it the existing readiness responder.
JAILBOX_DIR=$ROOT
export READINESS_CALLS="$FIXTURE/calls" READINESS_PAYLOAD="$FIXTURE/payload" READINESS_REPLY=$'ok\n'
# shellcheck disable=SC2016 # Parameters belong to the generated Podman stub.
printf '#!/bin/bash\nif [[ $1 = build ]]; then echo "$3" > %q; exit 0; fi\nif [[ $1 = run ]]; then echo "$4" > %q; exit 0; fi\nexec %q -I -B %q\n' "$FIXTURE/image" "$FIXTURE/container" "$(command -v python3)" "$ROOT/tests/fixtures/readiness-ssh.py" > "$FIXTURE/podman"
chmod 755 "$FIXTURE/podman"
# shellcheck disable=SC2031 # The probe adds its SSH shim in its own subshell.
export PATH="$FIXTURE:$PATH"
pass() { :; }
podman() {
    case "$1" in
        build) printf '%s\n' "$3" > "$FIXTURE/image" ;;
        run)
            [[ $2 = -d ]] || return 0
            printf '%s\n' "$4" > "$FIXTURE/container"
            ;;
        exec)
            # Only the hidden-path checker takes arguments; report a visible file.
            [[ $CASE != mask || $* != *' bash -s -- '* ]]
            ;;
        container)
            if [[ $CASE != image && $CASE != mask ]]; then printf '/project/lane/Containerfile\n'; fi
            ;;
        rm|image)
            printf '%s\n' "$*" >> "$FIXTURE/removals"
            # shellcheck disable=SC2031 # Called inside the probe subshell.
            [[ -d $project && -f $transport/ssh ]] || return 98
            if [[ $CASE = blocked && $* = *--ignore* ]]; then return 87; fi
            if [[ $CASE = image && $1 = image ]]; then return 87; fi
            ;;
        *) return 99 ;;
    esac
}
for CASE in exposed mask blocked image; do
    export TMPDIR="$FIXTURE/tmp-$CASE"
    mkdir "$TMPDIR"
    : > "$FIXTURE/removals"
    status=0
    assert_writable_lanes test-image 1000 > "$FIXTURE/output" 2>&1 || status=$?
    if [[ $status != 1 ]]; then cat "$FIXTURE/output"; exit 1; fi
    name=$(cat "$FIXTURE/container")
    image=$(cat "$FIXTURE/image")
    if [[ $CASE = image ]]; then
        grep -Fq "FAIL: could not remove mount probe image $image" "$FIXTURE/output"
        [[ $(grep -Fxc "rm -f --time 0 $name" "$FIXTURE/removals") = 5 ]]
        echo 'PASS: failed image removal fails a successful probe run'
        continue
    fi
    reason='hidden policy emitted a re-exposing overlay'
    if [[ $CASE = mask ]]; then reason='hidden exact under writable parent'; fi
    grep -Fq "FAIL: $reason" "$FIXTURE/output"
    expected="rm -f --time 0 $name
rm -f --time 0 --ignore $name"
    if [[ $CASE != blocked ]]; then
        expected+=$'\n'"image rm --ignore $image"
        rmdir "$TMPDIR"
    else
        grep -Fq "FAIL: could not remove mount probe $name" "$FIXTURE/output"
    fi
    [[ $(cat "$FIXTURE/removals") = "$expected" ]]
    echo "PASS: mount probe cleanup ($CASE)"
done
