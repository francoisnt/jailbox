declare -A NETWORK_STATE=([selected_network]="" [proxy_url]="" [filter_file]="" [proxy_conf_file]="")

initialize_network_state() {
    NETWORK_STATE=([selected_network]="" [proxy_url]="" [filter_file]="" [proxy_conf_file]="")
}

ensure_internal_network() {
    observed_resource_present "network:$1" && return 0
    record_launch_resource_attempt "network:$1"
    core_tool resource internal-network "$1" "$PROJECT_HASH" "${CONFIG_DIGEST_LABEL_ARGS[1]}"
}
internal_network_subnet() { core_tool resource subnet "$1"; }
proxy_ip_for_subnet() { core_tool resource proxy-ip "$1"; }

# Read-only engine checks against OBSERVED_* and requested policy. Refreshes
# NETWORK_STATE and SSH proxy settings; does not create, reconnect, or repair
# networks. Failed observation and incompatible dependencies refuse reuse.
inspect_network_compatibility() {
    local subnet result ip
    initialize_network_state
    result=$(core_tool network-policy "$CONTAINER_NAME" "$PROXY_NAME" "$NETWORK_NAME" "$VOLUME_NAME" "${EGRESS_ALLOW[0]-}" <<< "$RESOURCE_SNAPSHOT") || return 1
    case "$result" in
        'ok '*) subnet=${result#ok } ;;
        'refuse '*) refuse_sandbox "${result#refuse }" ;;
        *) die 'invalid network compatibility result' ;;
    esac
    if [ -n "${EGRESS_ALLOW[*]-}" ]; then
        NETWORK_STATE[selected_network]="${NETWORK_NAME}-internal"
        NETWORK_STATE[filter_file]="$SSH_DIR/tinyproxy-filter"
        NETWORK_STATE[proxy_conf_file]="$SSH_DIR/tinyproxy.conf"
        if observed_resource_present "network:${NETWORK_NAME}-internal"; then
            [[ -n "$subnet" ]] || die 'could not inspect internal subnet'
            ip=$(proxy_ip_for_subnet "$subnet") || return 1
            NETWORK_STATE[proxy_url]="http://$ip:8888"
        fi
    else
        NETWORK_STATE[selected_network]="$NETWORK_NAME"
    fi
}
