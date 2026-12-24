#!/bin/bash
# Check the real container mount reader against nested and masked paths.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
# The live mount checker validates exact mount flags across nested exceptions.
# A child mount below a mask remains forbidden even when its own flags are RO.
cat > "$fixture/mountinfo" <<'MOUNTS'
10 1 0:1 / /project ro - ext4 /dev/root rw
11 10 0:1 /a /project/a ro - ext4 /dev/root rw
12 11 0:1 /a/b /project/a/b rw - ext4 /dev/root rw
13 12 0:1 /a/b/c /project/a/b/c ro - ext4 /dev/root rw
14 13 0:1 /a/b/c/d /project/a/b/c/d rw - ext4 /dev/root rw
15 14 0:2 / /project/a/b/c/d/hidden ro - tmpfs tmpfs ro
MOUNTS
checker=$ROOT/src/container/runtime/lib/jailbox/readonly-mount.awk
[[ $(awk -f "$checker" "$fixture/mountinfo" ro /project ro /project/a rw /project/a/b \
    ro /project/a/b/c rw /project/a/b/c/d mask-directory /project/a/b/c/d/hidden) = 111111 ]] ||
    fail 'checker did not accept the declared nested mount modes'
[[ $(awk -f "$checker" "$fixture/mountinfo" ro /project/a/b ro /project/a/b/c/d) = 00 ]] ||
    fail 'writable mount accepted as readonly'
printf '16 15 0:1 /secret /project/a/b/c/d/hidden/child ro - ext4 /dev/root rw\n' >> "$fixture/mountinfo"
[[ $(awk -f "$checker" "$fixture/mountinfo" mask-directory /project/a/b/c/d/hidden) = 0 ]] ||
    fail 'mask checker accepted descendant overlay'
printf 'PASS: nested mount modes and concealed child overlays\n'
