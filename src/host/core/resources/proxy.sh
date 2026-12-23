validate_proxy_ready() {
    [[ -n "${EGRESS_ALLOW[*]-}" ]] || return 0
    local result
    result=$(core_tool resource proxy-ready "$SCRIPT_DIR/container/checks" "$RESOURCE_PROXY_GATEWAY" \
        "$PROXY_NAME" "${NETWORK_STATE[proxy_url]}" "${EGRESS_ALLOW[@]}") || return 1
    validation_result "$result"
}

validate_egress_session() {
    local result
    result=$(core_tool resource egress "$SSH_CONFIG" "$CONTAINER_NAME" "${1:-preflight}" \
        "${OBSERVED_PROXY_STATE:-running}" "${NETWORK_STATE[proxy_url]}" "${EGRESS_ALLOW[@]}") || return 1
    validation_result "$result"
}

proxy_files() {
    core_tool resource "$1" "$SCRIPT_DIR/container/tinyproxy/tinyproxy.conf" \
        "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}" "$2" "${EGRESS_ALLOW[@]}"
}

prepare_proxy_files() {
    local path
    ensure_runtime_directory || return 1
    for path in "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}"; do
        if [[ ! -e "$path" && ! -L "$path" ]]; then record_launch_host_path_attempt "$path"; fi
    done
    proxy_files proxy-files "$1"
}

validate_proxy_configuration() {
    local subnet result
    subnet=${RESOURCE_DETAIL[network:${NETWORK_NAME}-internal]-}
    [[ -n "$subnet" ]] || die 'could not inspect proxy subnet'
    result=$(proxy_files proxy-check "$subnet") || return 1
    validation_result "$result" || return 1
    compatibility_result container-policy "$PROXY_NAME" '' '' '' proxy \
        "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}"
}

start_proxy_container() {
    core_tool resource proxy-run "$PROXY_NAME" "${CONFIG_DIGEST_LABEL_ARGS[1]}" "$2" "$1" "$3" \
        "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}" "$PROXY_IMAGE" "${EGRESS_ALLOW[@]}"
}
