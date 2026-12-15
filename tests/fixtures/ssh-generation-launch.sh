#!/bin/bash
set -euo pipefail
# shellcheck source=src/host/core/project/hash.sh
source "$GENERATION_REPO/src/host/core/project/hash.sh"
# shellcheck source=src/host/core/configuration/version.sh
source "$GENERATION_REPO/src/host/core/configuration/version.sh"
# shellcheck source=src/host/core/checks/host.sh
source "$GENERATION_REPO/src/host/core/checks/host.sh"
# shellcheck source=src/host/core/project/paths.sh
source "$GENERATION_REPO/src/host/core/project/paths.sh"
# shellcheck source=src/host/core/configuration/load.sh
source "$GENERATION_REPO/src/host/core/configuration/load.sh"
# shellcheck source=src/host/core/project/identity.sh
source "$GENERATION_REPO/src/host/core/project/identity.sh"
# shellcheck source=src/host/core/resources/ssh.sh
source "$GENERATION_REPO/src/host/core/resources/ssh.sh"
# shellcheck source=src/host/core/resources/git-relay.sh
source "$GENERATION_REPO/src/host/core/resources/git-relay.sh"
# shellcheck source=src/host/core/resources/container.sh
source "$GENERATION_REPO/src/host/core/resources/container.sh"
# shellcheck source=src/host/core/commands/status.sh
source "$GENERATION_REPO/src/host/core/commands/status.sh"
# shellcheck source=src/host/core/resources/inventory.sh
source "$GENERATION_REPO/src/host/core/resources/inventory.sh"
# shellcheck source=src/host/core/resources/home.sh
source "$GENERATION_REPO/src/host/core/resources/home.sh"
# shellcheck source=src/host/core/commands/stop.sh
source "$GENERATION_REPO/src/host/core/commands/stop.sh"
# shellcheck source=src/host/core/resources/runtime-files.sh
source "$GENERATION_REPO/src/host/core/resources/runtime-files.sh"
# shellcheck source=src/host/core/commands/clean.sh
source "$GENERATION_REPO/src/host/core/commands/clean.sh"
# shellcheck source=src/host/core/commands/up.sh
source "$GENERATION_REPO/src/host/core/commands/up.sh"
# shellcheck source=src/host/core/checks/compatibility.sh
source "$GENERATION_REPO/src/host/core/checks/compatibility.sh"
# shellcheck disable=SC1091
source "$GENERATION_FIXTURE/launch-function"
die() { echo "$*" >&2; exit 1; }
SCRIPT_DIR="$GENERATION_REPO/src"
# shellcheck source=src/host/core/configuration/helpers.sh
source "$SCRIPT_DIR/host/core/configuration/helpers.sh"
PROJECT_DIR="$GENERATION_FIXTURE"
PROJECT_STATE_ROOT="$GENERATION_FIXTURE/launch-state"
PROJECT_HASH="$GENERATION_FAILURE"
CONTAINER_NAME=jailbox-test
MANAGED_USER=jailbox
NETWORK_SSH_SESSION_ENV=()
HOME_SETUP_SCRIPT=''
GIT_RELAY_DIR=''
FORWARD_RECOVERY=false
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
initialize_ssh_state
initialize_runtime_ids() { :; }
detect_git_relay() { GIT_RELAY_ACTIVE=false; }
validate_hidden_git_paths() { :; }
validate_git_relay_remotes() { :; }
capture_forwarding_policy() { :; }
validate_forwarding_reuse() { :; }
describe_forwarding_policy() { :; }
prepare_git_relay() { :; }
forwarding_enabled() { return 1; }
PROXY_NAME=jailbox-test-proxy
VOLUME_NAME=jailbox-test-home
inspect_sandbox_compatibility() { OBSERVED_DEV_STATE=absent; }
build_current_proxy_image() { :; }
validate_existing_sandbox_health() { :; }
validate_configured_readonly_paths() { :; }
select_ssh_port() { LOCAL_PORT=50222; }
inspect_development_ssh_port() { printf '50222\n'; }
refresh_compatibility_observation() { :; }
require_compatible_home() { :; }
compute_config_digest() { :; }
require_compatible_project_resources() { :; }
build_or_select_dev_image() { :; }
validate_dev_image() { :; }
finalize_project_path_policy() { :; }
build_jailbox_image() { :; }
configure_network() { :; }
build_project_mounts() {
    validate_ssh_generation || return 1
    printf 'mounts\n' >> "$GENERATION_FIXTURE/reached-$GENERATION_FAILURE"
    [ "$GENERATION_FAILURE" != before ]
}
publish_runtime_path_policy() {
    local rules_dir="$SSH_GENERATION_DIR/path-policy"
    mkdir -m 755 -- "$rules_dir" && printf 'fixture path rules\n' > "$rules_dir/path-policy.txt"
}
create_home_volume() { :; }
start_jailbox_container() {
    # The new pin and rules file must already exist when the engine is invoked.
    validate_ssh_generation || return 1
    [ -f "$SSH_GENERATION_DIR/path-policy/path-policy.txt" ] || return 1
    printf 'run\n' >> "$GENERATION_FIXTURE/reached-$GENERATION_FAILURE"
    printf '%064d' 1 > "$SSH_GENERATION_DIR/container-id"
    chmod 640 "$SSH_GENERATION_DIR/container-id"
    touch "$GENERATION_FIXTURE/container-$GENERATION_FAILURE"
    [ "$GENERATION_FAILURE" != during ]
}
wait_for_ssh() {
    printf 'wait\n' >> "$GENERATION_FIXTURE/reached-$GENERATION_FAILURE"
    return 1
}
podman() {
    case "$1 $2" in
        'container exists') [ "$3" = "$CONTAINER_NAME" ] && [ -f "$GENERATION_FIXTURE/container-$GENERATION_FAILURE" ] ;;
        'volume exists'|'volume rm') return 1 ;;
        'rm -f')
            [ -f "$KEY_FILE" ] || exit 1
            rm "$GENERATION_FIXTURE/container-$GENERATION_FAILURE"
            ;;
        *) return 125 ;;
    esac
}
bring_up_sandbox
