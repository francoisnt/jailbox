# project — identity

PROJECT_HASH=""
PROJECT_RESOURCE_PREFIX=""
PROJECT_STATE_ROOT=""
CONTAINER_NAME=""
PROXY_NAME=""
PROXY_IMAGE=""
VOLUME_NAME=""
NORMAL_VOLUME_NAME=""
MAINTENANCE_VOLUME_NAME=""
LAUNCH_MODE=normal
NETWORK_NAME=""
LOCAL_PORT=""
MY_UID=""
MANAGED_USER="jailbox"
REMOTE_PATH="/home/jailbox/project"

project_path_hash() {
    jailbox_project_hash_for_path "$PROJECT_DIR"
}

initialize_project_names() {
    # Identity is derived before any preflight, so a host with neither
    # SHA-256 tool fails here — with the dependency diagnostic the hash helper
    # prints — instead of continuing with an empty or partial name.
    PROJECT_HASH=$(project_path_hash) || die "could not derive project identity"
    # Podman resources carry the project name for readability; the hash of
    # the full path remains the identity. State directories below stay keyed
    # on the hash alone.
    PROJECT_RESOURCE_PREFIX=$(jailbox_resource_prefix_for_path "$PROJECT_DIR") || die "could not derive project resource identity"
    PROJECT_STATE_ROOT="${XDG_STATE_HOME:-$HOME/.local/state}/jailbox"
    CONTAINER_NAME="${PROJECT_RESOURCE_PREFIX}"
    PROXY_NAME="${PROJECT_RESOURCE_PREFIX}-proxy"
    PROXY_IMAGE="${PROJECT_RESOURCE_PREFIX}-proxy"
    NORMAL_VOLUME_NAME="${PROJECT_RESOURCE_PREFIX}-home"
    MAINTENANCE_VOLUME_NAME="${PROJECT_RESOURCE_PREFIX}-maintenance-home"
    VOLUME_NAME="$NORMAL_VOLUME_NAME"
    LAUNCH_MODE=normal
    NETWORK_NAME="${PROJECT_RESOURCE_PREFIX}-net"
}

initialize_runtime_ids() {
    local offset

    # Stable port derived from the full project path (49152-65534).
    offset=$(jailbox_project_hash_port_offset "$PROJECT_HASH") || exit 1
    LOCAL_PORT=$(( 49152 + offset ))
    MY_UID=$(id -u)
}

select_launch_mode() {
    case "$1" in
        normal) VOLUME_NAME=$NORMAL_VOLUME_NAME ;;
        maintenance) VOLUME_NAME=$MAINTENANCE_VOLUME_NAME ;;
        *) die 'invalid sandbox mode' ;;
    esac
    LAUNCH_MODE=$1
}

# Recovery names the core command for the selected launch or recorded mode.
launch_command() {
    if [[ "$LAUNCH_MODE" = maintenance ]]; then
        printf 'jailbox up-maintain\n'
    else
        printf 'jailbox up\n'
    fi
}

inspect_launch_mode() {
    local result
    result=$(podman container inspect "$CONTAINER_NAME" --format '{{with index .Config.Labels "jailbox.launch-mode"}}{{if eq . "normal"}}normal{{else if eq . "maintenance"}}maintenance{{else}}invalid{{end}}{{else}}normal{{end}}') || return 1
    case "$result" in
        normal|maintenance) printf '%s\n' "$result" ;;
        *) die 'invalid recorded sandbox mode' ;;
    esac
}
