#!/bin/bash
# Managed user selection in container setup.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
printf 'root:x:0:0:root:/root:/bin/sh\nnode:x:1000:1000::/home/node:/bin/sh\n' > "$fixture/passwd"
printf 'root:x:0:\nnode:x:1000:\noccupied:x:1001:\n' > "$fixture/group"
select_id() {
    awk -v preferred="$1" -f "$ROOT/src/container/select-user-id.awk" "$fixture/passwd" "$fixture/group"
}
[[ $(select_id 1000) = 1002 && $(select_id 1234) = 1234 && $(select_id 0) = 1002 ]]
# shellcheck disable=SC2016 # Deliberately untrusted literal input.
[[ $(select_id 999999) = 1002 && $(select_id '$(false)') = 1002 ]]
awk 'BEGIN { for (i=1000;i<=60000;i++) print "user" i ":x:" i ":" }' > "$fixture/group"
if select_id 1000; then fail 'exhausted IDs accepted'; fi
printf 'PASS: unused user/group selection, preferred ID, root refusal and exhaustion\n'
