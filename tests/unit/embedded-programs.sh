#!/bin/bash
# Extracted programs must retain their data and failure contracts.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
python3 "$ROOT/tests/unit/container-start.py"
mkdir -m 700 "$tmp/home"
# Execute a real wrapper stage that returns on build failure. Its EXIT cleanup
# runs after function locals disappear and must retain the container identity.
result=0
(
    # Runner is checked separately; this fixture replaces its dependencies.
    # shellcheck source=/dev/null
    source "$ROOT/tests/integration/wrapper-images.sh"
    # shellcheck disable=SC2034 # Inputs to the runner stage.
    PASSED=0 FAILED=0 JAILBOX_DIR=$ROOT BASE_IMAGE_DEBIAN=debian BASE_IMAGE_ALPINE=alpine BASE_IMAGE_FEDORA=fedora
    # shellcheck disable=SC2329 # Called by the runner stage.
    stage_port() { printf '2222\n'; }
    # shellcheck disable=SC2329
    stage_forward_port() { printf '2223\n'; }
    # shellcheck disable=SC2329
    podman() { printf '%s\n' "$*" >> "$tmp/engine"; }
    # shellcheck disable=SC2329
    test_log_capture() { : > "$1"; return 1; }
    # shellcheck disable=SC2329 # Called by the runner stage.
    fail() { FAILED=$((FAILED + 1)); }
    run_case debian "$tmp"
) > "$tmp/stage-output" 2>&1 || result=$?
[[ "$result" = 1 ]] || fail 'wrapper cleanup changed build failure status'
[[ $(cat "$tmp/debian.counts") = '0 1' ]] || fail 'wrapper cleanup lost stage counts'
[[ $(grep -Fxc 'rm jailbox-test-debian-ctr' "$tmp/engine") = 2 ]] || fail 'wrapper cleanup lost container identity after return'

HOME="$tmp/home" bash "$ROOT/tests/lib/sandbox/check-managed-proxy.sh" absent
HOME="$tmp/home" "$ROOT/src/libexec/native/jailbox-container" dev downloader enable http://127.0.0.1:8888
for client in curl wget; do
    HOME="$tmp/home" bash "$ROOT/tests/lib/sandbox/check-managed-proxy.sh" "$client" http://127.0.0.1:8888
    if HOME="$tmp/home" bash "$ROOT/tests/lib/sandbox/check-managed-proxy.sh" "$client" http://wrong:8888; then
        fail 'managed proxy check accepted the wrong URL'
    fi
done
if HOME="$tmp/home" bash "$ROOT/tests/lib/sandbox/check-managed-proxy.sh" absent; then
    fail 'managed proxy check missed stale settings'
fi
if command -v python3 >/dev/null 2>&1; then
    python3 "$ROOT/tests/lib/editor/build-proof-vsix.py" "$ROOT/tests/e2e/fixtures/proof-extension" "$tmp/proof extension.vsix"
    python3 -m zipfile -t "$tmp/proof extension.vsix"
else
    printf 'SKIP: proof extension packaging requires python3 (editor prerequisite)\n'
fi
printf 'PASS: wrapper cleanup, downloader checks and proof packaging preserve their contracts\n'
