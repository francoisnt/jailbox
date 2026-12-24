#!/bin/bash
# Batched checks retain each refusal and reject malformed/failed producers.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
payload_path=$PATH
(
    # Exercise the runtime mount assertions with an independent SSH responder.
    # shellcheck source=tests/integration/runtime-security.sh
    source "$ROOT/tests/integration/runtime-security.sh"
    mkdir "$tmp/transport" "$tmp/runtime-project"
    mkdir -p "$tmp/runtime-project/.github/workflows"
    printf 'unchanged\n' > "$tmp/runtime-project/Dockerfile"
    printf '#!%s -IB\n' "$(command -v python3)" > "$tmp/transport/ssh"
    cat "$ROOT/tests/fixtures/readiness-ssh.py" >> "$tmp/transport/ssh"
    chmod 755 "$tmp/transport/ssh"
    export READINESS_CALLS="$tmp/ssh-calls"
    export READINESS_RUNTIME=true READINESS_REPLY=$'ok\n'
    PATH="$tmp/transport:$payload_path" wrapper_test Decoys fixture-config "$tmp/runtime-project"
    [[ $(wc -l < "$tmp/ssh-calls") = 3 ]] || fail 'missing runtime checks'
)
