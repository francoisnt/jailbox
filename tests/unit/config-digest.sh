#!/bin/bash
# Resource compatibility and wrapper build inputs. Go covers digest encoding.
set -euo pipefail

TEST_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$TEST_DIR/../.." && pwd)"

# shellcheck source=tests/lib/core.sh
source "$JAILBOX_DIR/tests/lib/core.sh" "$JAILBOX_DIR/src"

FIXTURE=$(mktemp -d)
FIXTURE=$(cd "$FIXTURE" && pwd -P)
trap 'rm -rf "$FIXTURE"' EXIT

PASSED=0
FAILED=0

pass() { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail() { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

# A relocated unstamped runtime must produce the same labels as checkout.
(
    export JAILBOX_CONFIG_DEV_IMAGE=fixture
    PROJECT_DIR="$FIXTURE"
    load_environment_config
    compute_config_digest launch
    checkout=$CONFIG_DIGEST
    mkdir -p "$FIXTURE/installed/libexec"
    cp -R "$SCRIPT_DIR/host" "$SCRIPT_DIR/public-api.sh" "$FIXTURE/installed/"
    ln -s "$SCRIPT_DIR/libexec/jailbox-core" "$FIXTURE/installed/libexec/jailbox-core"
    # shellcheck source=tests/lib/core.sh
    source "$JAILBOX_DIR/tests/lib/core.sh" "$FIXTURE/installed"
    load_environment_config
    compute_config_digest launch
    [[ "$CONFIG_DIGEST" = "$checkout" ]]
)
pass 'unstamped installed and checkout runtimes agree'

echo "── compatibility gate ──"

mkdir -p "$FIXTURE/bin"
export LABEL_FIXTURE_PYTHON LABEL_INSPECTION_FIXTURE="$JAILBOX_DIR/tests/fixtures/label-inspection.py"
LABEL_FIXTURE_PYTHON=$(command -v python3)
cp "$JAILBOX_DIR/tests/fixtures/digest-podman.sh" "$FIXTURE/bin/podman"
chmod +x "$FIXTURE/bin/podman"

GATE_DIGEST=$(printf 'gate' | sha256sum | cut -d' ' -f1)
OTHER_DIGEST=$(printf 'other' | sha256sum | cut -d' ' -f1)

gate_state() {
    local dir

    dir=$(mktemp -d "$FIXTURE/gate.XXXXXX")
    printf '%s\n' "$dir"
}

put_resource() {
    printf '%s\n' "${3:-}" > "$1/$2"
}

run_compatibility_gate() {
    (
        PATH="$FIXTURE/bin:$PATH"
        export FAKE_PODMAN_STATE="$1"
        CONTAINER_NAME="jailbox-gate"
        PROXY_NAME="jailbox-gate-proxy"
        NETWORK_NAME="jailbox-gate-net"
        VOLUME_NAME="jailbox-gate-home"
        CONFIG_DIGEST="$GATE_DIGEST"
        # shellcheck disable=SC2031 # The parent retains its original checkout declarations.
        CONFIG_DIGEST_LABEL_ARGS=(--label "$CONFIG_DIGEST_LABEL=$CONFIG_DIGEST")
        refresh_compatibility_observation
        require_compatible_project_resources
    ) 2>&1
}

assert_gate_accepts() {
    local desc="$1" state="$2" output status=0

    output=$(run_compatibility_gate "$state") || status=$?
    if [ "$status" -eq 0 ]; then
        pass "$desc"
    else
        fail "$desc ($output)"
    fi
}

assert_gate_refuses() {
    local desc="$1" state="$2"
    shift 2
    local output status=0 needle

    output=$(run_compatibility_gate "$state") || status=$?
    if [ "$status" -eq 0 ]; then
        fail "$desc (the gate accepted it)"
        return
    fi
    for needle in "$@"; do
        if [[ "$output" != *"$needle"* ]]; then
            fail "$desc (diagnostic lacks '$needle': $output)"
            return
        fi
    done
    pass "$desc"
}

state=$(gate_state)
assert_gate_accepts "an empty project accepts the current digest" "$state"

state=$(gate_state)
for resource in container.jailbox-gate container.jailbox-gate-proxy \
    network.jailbox-gate-net network.jailbox-gate-net-internal \
    network.jailbox-gate-net-external; do
    put_resource "$state" "$resource" "jailbox.config-digest=$GATE_DIGEST"
done
assert_gate_accepts "a complete matching inventory is compatible" "$state"

put_resource "$state" volume.jailbox-gate-home "jailbox.config-digest=$OTHER_DIGEST"
assert_gate_accepts "the home volume is outside the digest inventory" "$state"

state=$(gate_state)
put_resource "$state" network.jailbox-gate-net
assert_gate_refuses "an unlabeled network is incompatible" "$state" \
    "no configuration digest label" "jailbox stop"

state=$(gate_state)
put_resource "$state" network.jailbox-gate-net "jailbox.config-digest=not-a-digest"
assert_gate_refuses "a malformed digest label is incompatible" "$state" \
    "malformed configuration digest label" "jailbox stop"

state=$(gate_state)
put_resource "$state" container.jailbox-gate "jailbox.config-digest=$OTHER_DIGEST"
assert_gate_refuses "a mismatched container refuses with stop guidance" "$state" \
    "container 'jailbox-gate'" "jailbox stop"

state=$(gate_state)
put_resource "$state" container.jailbox-gate "jailbox.config-digest=$GATE_DIGEST"
put_resource "$state" container.jailbox-gate-proxy "jailbox.config-digest=$OTHER_DIGEST"
assert_gate_refuses "an inconsistent pair of containers refuses" "$state" \
    "container 'jailbox-gate-proxy'" "jailbox stop"

# The plain network is the only one a proxy-less configuration requests; a
# stale internal network from the other mode must still refuse.
state=$(gate_state)
put_resource "$state" network.jailbox-gate-net "jailbox.config-digest=$GATE_DIGEST"
put_resource "$state" network.jailbox-gate-net-internal "jailbox.config-digest=$OTHER_DIGEST"
assert_gate_refuses "a stale network outside the requested mode refuses" "$state" \
    "network 'jailbox-gate-net-internal'" "jailbox stop"

state=$(gate_state)
put_resource "$state" container.jailbox-gate "jailbox.config-digest=$OTHER_DIGEST"
put_resource "$state" network.jailbox-gate-net-external "jailbox.config-digest=$OTHER_DIGEST"
assert_gate_refuses "every incompatible member is named" "$state" \
    "container 'jailbox-gate'" "network 'jailbox-gate-net-external'" "jailbox stop"

echo ""
(
    SCRIPT_DIR="$FIXTURE/image-[inputs]/src"
    mkdir -p "$SCRIPT_DIR/container/tinyproxy" "$SCRIPT_DIR/container/checks"
    printf 'setup\n' > "$SCRIPT_DIR/container/setup.sh"
    printf 'proxy\n' > "$SCRIPT_DIR/container/tinyproxy/Containerfile"
    before=$(jailbox_install_cache_bust)
    printf 'validation\n' > "$SCRIPT_DIR/container/checks/validate-session.sh"
    [[ $(jailbox_install_cache_bust) = "$before" ]]
    printf 'changed validation\n' >> "$SCRIPT_DIR/container/checks/validate-session.sh"
    [[ $(jailbox_install_cache_bust) = "$before" ]]
    printf 'proxy validation\n' > "$SCRIPT_DIR/container/checks/proxy-route.awk"
    [[ $(jailbox_install_cache_bust) = "$before" ]]
    mkdir "$SCRIPT_DIR/container/checks/future"
    printf 'another streamed check\n' > "$SCRIPT_DIR/container/checks/future/check.sh"
    [[ $(jailbox_install_cache_bust) = "$before" ]]
    printf 'changed setup\n' >> "$SCRIPT_DIR/container/setup.sh"
    after=$(jailbox_install_cache_bust)
    [[ "$after" != "$before" ]]
    mkdir -p "$SCRIPT_DIR/container/runtime/bin"
    printf 'decoder\n' > "$SCRIPT_DIR/container/runtime/bin/jailbox-test-runtime-helper"
    before=$(jailbox_install_cache_bust)
    printf 'changed decoder\n' >> "$SCRIPT_DIR/container/runtime/bin/jailbox-test-runtime-helper"
    [[ $(jailbox_install_cache_bust) != "$before" ]]
    mkdir -p "$SCRIPT_DIR/container/runtime/lib/jailbox"
    before=$(jailbox_install_cache_bust)
    printf 'installed mount check\n' > "$SCRIPT_DIR/container/runtime/lib/jailbox/readonly-mount.awk"
    [[ $(jailbox_install_cache_bust) != "$before" ]]
    printf 'changed proxy\n' >> "$SCRIPT_DIR/container/tinyproxy/Containerfile"
    [[ $(jailbox_install_cache_bust) != "$after" ]]
    mkdir -p "$SCRIPT_DIR/host/core"
    mkdir -p "$SCRIPT_DIR/host/core/resources"
    cp "$JAILBOX_DIR/src/host/core/resources/images.sh" "$SCRIPT_DIR/host/core/resources/"
    sed -n '/^wrapper_install_cache_bust()/,/^)/p' "$JAILBOX_DIR/tests/integration/wrapper-images.sh" > "$FIXTURE/wrapper-cache.sh"
    # shellcheck disable=SC1091 # Extract the real preparation helper, not main.
    source "$FIXTURE/wrapper-cache.sh"
    [[ $(JAILBOX_DIR=${SCRIPT_DIR%/src} wrapper_install_cache_bust) = "$(jailbox_install_cache_bust)" ]]
    # A runtime tree that links container/, like the lifecycle fixture, reuses
    # the same wrapper build inputs.
    expected=$(jailbox_install_cache_bust)
    mkdir "$FIXTURE/linked-runtime"
    ln -s "$SCRIPT_DIR/container" "$FIXTURE/linked-runtime/container"
    [[ $(SCRIPT_DIR="$FIXTURE/linked-runtime" jailbox_install_cache_bust) = "$expected" ]]
)
pass 'image cache tracks image inputs without depending on streamed validation'
echo "Configuration digest: $PASSED passed, $FAILED failed"
[ "$FAILED" -eq 0 ]
