#!/bin/bash
# Source once per fixture scope, before assigning fixture state or stubs.
# The argument is the runtime root (src/ in a checkout, bundle root installed).
# Use the real entry boundary so tests do not maintain a second module order.
SCRIPT_DIR=$1
# shellcheck source=src/public-api.sh
source "$SCRIPT_DIR/public-api.sh"
# shellcheck source=src/host/api-support.sh
source "$SCRIPT_DIR/host/api-support.sh"
initialize_public_api_lookups
# shellcheck source=src/host/core/entry.sh
source "$SCRIPT_DIR/host/core/entry.sh"

# Inspect the same Go mount arguments used at launch and supply them to passive probes.
build_project_mounts() {
    local source result mask
    local -a options
    PROJECT_MOUNTS=()
    HIDDEN_MASK_OPTIONS=()
    finalize_project_path_policy "${1:-initialize}" || return 1
    source=$(project_root_mount_source) || return 1
    result=$(core_tool resource mounts "$source" "$REMOTE_PATH" "${#EFFECTIVE_OVERLAYS[@]}" \
        "${EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}") || return 1
    mapfile -t options <<< "$result"
    [[ "${options[0]}" = mask$'\t'* ]] || die 'incomplete mount arguments'
    mask=${options[0]#*$'\t'}
    # shellcheck disable=SC2034 # Read by path-policy tests and runtime-security probes.
    [[ -z "$mask" ]] || HIDDEN_MASK_OPTIONS=(--security-opt "$mask")
    # shellcheck disable=SC2034 # Read by mount tests and runtime-security probes.
    PROJECT_MOUNTS=("${options[@]:1}")
}

# Resource fixtures set individual shell values to exercise the remaining
# Bash consumers. Supply those overrides to their Go configuration calls.
apply_config_defaults() {
    local entry key
    for entry in "${CONFIG_DEFAULTS[@]}"; do
        key=${entry%%=*}
        if is_config_array_key "$key"; then
            set_config_array "$key"
        else
            printf -v "$key" '%s' "${entry#*=}"
        fi
    done
}

set_config_array() {
    local -n target="$1"
    shift
    # shellcheck disable=SC2034
    target=("$@")
}

project_config() (
    local name key i operation=$1
    shift
    while IFS= read -r name; do unset "$name"; done < <(environment_config_names)
    for key in "${CONFIG_SCALAR_KEYS[@]}"; do
        export "JAILBOX_CONFIG_$key=${!key}"
    done
    for key in "${CONFIG_ARRAY_KEYS[@]}"; do
        local -n items="$key"
        for i in "${!items[@]}"; do
            export "JAILBOX_CONFIG_${key}_$i=${items[i]}"
        done
    done
    core_tool "$operation" "$PROJECT_DIR" "$@"
)
apply_config_defaults
