# Only a successful core reply of false establishes absence.
jailbox_resource_exists() {
    local result
    result=$(core_tool inventory exists "$1" "$2") || return 2
    case "$result" in
        true) return 0 ;;
        false) return 1 ;;
        *) return 2 ;;
    esac
}

# Shared project resource names, in dependency-safe removal order. Consumers
# choose their own inspection scope; listing names does not inspect Podman.
project_resource_targets() {
    # shellcheck disable=SC2178 # Nameref receives an array name.
    local -n targets_ref="$1"
    [[ -n "$VOLUME_NAME" ]] || die 'internal error: project home identities not initialized'
    # shellcheck disable=SC2034 # Published through the caller's nameref.
    targets_ref=(
        "container:$CONTAINER_NAME" "container:$PROXY_NAME"
        "network:$NETWORK_NAME" "network:${NETWORK_NAME}-internal"
        "network:${NETWORK_NAME}-external" "volume:$VOLUME_NAME"
    )
}

# Probe the shared inventory plus any extra targets.
resolve_project_resources() {
    local result_name="$1"
    shift
    local -a targets=()
    project_resource_targets targets || return 1
    local records
    records=$(core_tool inventory present "${targets[@]}" "$@") || return 1
    if [[ -n "$records" ]]; then
        mapfile -t "$result_name" <<< "$records"
    else
        mapfile -t "$result_name" </dev/null
    fi
}

remove_project_resources() {
    [[ -n "$*" ]] || return 0
    core_tool inventory remove "$@"
}
