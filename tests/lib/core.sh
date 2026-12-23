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
