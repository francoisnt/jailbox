# Private helper paths are relative to the CLI in both layouts.
core_tool() {
    local program="$SCRIPT_DIR/libexec/jailbox-core" version
    require_private_program "$program" || return 1
    read_jailbox_version version || return 1
    "$program" "$version" "$@"
}

require_private_program() {
    if [[ ! -f "$1" || ! -x "$1" ]]; then
        printf 'Error: jailbox helper is missing or not executable: %s. Build checkout programs with scripts/build-programs.sh or reinstall jailbox.\n' "$1" >&2
        return 1
    fi
}

container_helper_command() {
    local version
    read_jailbox_version version || return 1
    printf '/usr/local/lib/jailbox/jailbox-container %s' "$version"
}

# Private adapter for the remaining Bash resource and lifecycle commands.
PROJECT_HASH=""
PROJECT_RESOURCE_PREFIX=""
PROJECT_STATE_ROOT=""
CONTAINER_NAME=""
PROXY_NAME=""
PROXY_IMAGE=""
VOLUME_NAME=""
NETWORK_NAME=""
MY_UID=""
MANAGED_USER="jailbox"
REMOTE_PATH="/home/jailbox/project"
CONFIG_DIGEST_LABEL="jailbox.config-digest"

initialize_project_names() {
    local identity
    identity=$(core_tool project-identity "$PROJECT_DIR") || die "could not derive project identity"
    PROJECT_HASH=${identity%%$'\t'*}
    PROJECT_RESOURCE_PREFIX=${identity#*$'\t'}
    [[ "$PROJECT_HASH" =~ ^[0-9a-f]{12}$ && "$PROJECT_RESOURCE_PREFIX" =~ ^jailbox-([a-z0-9-]+-)?$PROJECT_HASH$ ]] || die 'invalid project identity'
    PROJECT_STATE_ROOT="${XDG_STATE_HOME:-$HOME/.local/state}/jailbox"
    CONTAINER_NAME="$PROJECT_RESOURCE_PREFIX"
    PROXY_NAME="$PROJECT_RESOURCE_PREFIX-proxy"
    PROXY_IMAGE="$PROJECT_RESOURCE_PREFIX-proxy"
    VOLUME_NAME="$PROJECT_RESOURCE_PREFIX-home"
    NETWORK_NAME="$PROJECT_RESOURCE_PREFIX-net"
}

initialize_runtime_ids() {
    MY_UID=$EUID
}

validate_project_boundary() {
    core_tool project-boundary "$PROJECT_DIR" "${HOME:-}" "${XDG_STATE_HOME:-${HOME:-}/.local/state}/jailbox"
}

# Decode the complete successful reply in declaration order. Only trusted
# names from public-api.sh can be assignment targets. Values are literal.
load_environment_config() {
    local records key name value count i
    records=$(core_tool config-load) || return 1
    {
        for key in "${CONFIG_SCALAR_KEYS[@]}"; do
            IFS=$'\t' read -r name value && [[ "$name" = "$key" ]] || die 'invalid scalar configuration record'
            printf -v "$key" '%s' "$value" || return 1
        done
        for key in "${CONFIG_ARRAY_KEYS[@]}"; do
            IFS=$'\t' read -r name count && [[ "$name" = "$key" && "$count" =~ ^(0|[1-9][0-9]*)$ ]] || die 'invalid array configuration record'
            # shellcheck disable=SC2178
            local -n members="$key"
            members=()
            for ((i=0; i<count; i++)); do
                IFS= read -r value && [[ -n "$value" ]] || die 'missing configuration member'
                members+=("$value")
            done
        done
        IFS= read -r value && [[ "$value" = end ]] || die 'incomplete configuration reply'
    } <<< "$records"
}

project_config() {
    local operation=$1
    shift
    core_tool "$operation" "$PROJECT_DIR" "$@"
}

initialize_config_digest_state() {
    CONFIG_DIGEST=""
    CONFIG_DIGEST_LABEL_ARGS=()
}

is_config_digest_value() {
    [[ "$1" =~ ^[0-9a-f]{64}$ ]]
}

compute_config_digest() {
    local result
    local -a fields
    result=$(project_config config-digest "$GIT_RELAY_ACTIVE" "$1") || return 1
    mapfile -t fields <<< "$result"
    is_config_digest_value "${fields[0]}" || die 'invalid configuration digest'
    SELECTED_DEV_CONTAINERFILE_INPUT=${fields[1]-}
    SELECTED_DEV_CONTAINERFILE=${fields[2]-}
    CONFIG_DIGEST=${fields[0]}
    CONFIG_DIGEST_LABEL_ARGS=(--label "$CONFIG_DIGEST_LABEL=$CONFIG_DIGEST")
}

assert_config_digest_ready() {
    if ! is_config_digest_value "${CONFIG_DIGEST:-}" ||
        [ "${#CONFIG_DIGEST_LABEL_ARGS[@]}" -ne 2 ]; then
        die "internal error: policy-bearing resources require a computed configuration digest"
    fi
}
