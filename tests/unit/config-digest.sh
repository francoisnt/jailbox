#!/bin/bash
# Resource compatibility and wrapper build inputs. Go covers digest encoding.
set -euo pipefail

TEST_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$TEST_DIR/../.." && pwd)"

FIXTURE=$(mktemp -d)
FIXTURE=$(cd "$FIXTURE" && pwd -P)
trap 'rm -rf "$FIXTURE"' EXIT

# A relocated unstamped runtime must produce the same labels as checkout.
runtime_digest() (
    # shellcheck source=tests/lib/core.sh
    source "$JAILBOX_DIR/tests/lib/core.sh" "$1"
    export JAILBOX_CONFIG_DEV_IMAGE=fixture
    PROJECT_DIR="$FIXTURE"
    load_environment_config
    compute_config_digest launch
    [[ -n "$CONFIG_DIGEST" ]]
    printf '%s\n' "$CONFIG_DIGEST"
)

runtime_digest "$JAILBOX_DIR/src" > "$FIXTURE/checkout"
mkdir -p "$FIXTURE/installed/libexec"
cp -R "$JAILBOX_DIR/src/host" "$JAILBOX_DIR/src/public-api.sh" "$FIXTURE/installed/"
cp "$CONVERGENCE_TEST_CORE" "$FIXTURE/installed/libexec/jailbox-core"
CONVERGENCE_TEST_CORE="$FIXTURE/installed/libexec/jailbox-core" runtime_digest "$FIXTURE/installed" > "$FIXTURE/installed.digest"
cmp "$FIXTURE/checkout" "$FIXTURE/installed.digest"
echo 'PASS: unstamped installed and checkout runtimes agree'
