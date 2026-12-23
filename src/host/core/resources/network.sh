jailbox_project_hash_port_offset() {
    local hash

    hash="$1"
    # Reject anything but a complete project hash: an empty or truncated value
    # would silently collapse distinct projects onto one offset.
    if [[ ! "$hash" =~ ^[0-9a-f]{12}$ ]]; then
        echo "Error: internal error: port offset requires a 12-character project hash" >&2
        return 1
    fi
    # The first 8 characters are enough: 32 bits covers the 0-16382 offset
    # range and stays inside shell arithmetic limits.
    printf '%s\n' "$((16#${hash:0:8} % 16383))"
}

# Network state and resource validation.

declare -A NETWORK_STATE=(
    [selected_network]=""
    [internal_network]=""
    [proxy_url]=""
    [no_proxy]=""
    [filter_file]=""
    [proxy_conf_file]=""
)
# Network owns these outputs. Container launch consumes selected_network;
# validation consumes internal_network; editor/downloader configuration consumes
# proxy_url and no_proxy; proxy startup alone consumes the rendered file paths.
NETWORK_SSH_SESSION_ENV=()

initialize_network_state() {
    NETWORK_STATE=(
        [selected_network]=""
        [internal_network]=""
        [proxy_url]=""
        [no_proxy]=""
        [filter_file]=""
        [proxy_conf_file]=""
    )
    NETWORK_SSH_SESSION_ENV=()
}

configure_proxy_env() {
    local existing_subnet

    # Single source for the proxy URL and no-proxy list. Other modules read
    # these values from the network-owned state map.
    if [ -z "${NETWORK_STATE[proxy_url]}" ] && [ -n "${EGRESS_ALLOW[*]-}" ]; then
        # Preserve a live collision-fallback subnet; before network creation,
        # the deterministic candidate supplies the endpoint.
        existing_subnet=$(internal_network_subnet "${NETWORK_NAME}-internal" || true)
        if [ -n "$existing_subnet" ]; then
            NETWORK_STATE[proxy_url]="http://$(proxy_ip_for_subnet "$existing_subnet"):8888"
        else
            NETWORK_STATE[proxy_url]="http://$(proxy_internal_ip):8888"
        fi
    fi
    [[ "${NETWORK_STATE[proxy_url]}" =~ ^http://([0-9]{1,3}\.){3}[0-9]{1,3}:8888$ ]] || die 'could not determine an internal proxy IPv4 URL'
    NETWORK_STATE[no_proxy]="localhost,127.0.0.1"
    # The client config carries these values. Container startup also receives
    # proxy_url and supplies them through server SetEnv for clients that ignore
    # the SSH Host block's environment directives.
    NETWORK_SSH_SESSION_ENV=(
        "HTTP_PROXY=${NETWORK_STATE[proxy_url]}"
        "HTTPS_PROXY=${NETWORK_STATE[proxy_url]}"
        "http_proxy=${NETWORK_STATE[proxy_url]}"
        "https_proxy=${NETWORK_STATE[proxy_url]}"
        "NO_PROXY=${NETWORK_STATE[no_proxy]}"
        "no_proxy=${NETWORK_STATE[no_proxy]}"
    )
}

# Create the internal egress network, falling back across candidate subnets:
# podman network create --subnet fails outright when another network — a
# different jailbox project's or anything else on the host — already claims
# the range.
ensure_internal_network() {
    local internal_net attempt candidate diagnostic

    internal_net="$1"
    observed_resource_present "network:$internal_net" && return 0

    record_launch_resource_attempt "network:$internal_net"
    for ((attempt = 0; attempt < 20; attempt++)); do
        candidate=$(proxy_internal_subnet "$attempt") || return 1
        if diagnostic=$(podman network create --internal --disable-dns --subnet "$candidate" \
            "${CONFIG_DIGEST_LABEL_ARGS[@]}" "$internal_net" 2>&1 >/dev/null); then
            return 0
        fi
    done
    printf 'Last Podman network creation diagnostic: %s\n' "${diagnostic:-no diagnostic returned}" >&2
    die "could not create internal network $internal_net (tried 20 subnet candidates in 10.240.0.0/16)"
}

internal_network_subnet() {
    podman network inspect "$1" --format '{{ (index .Subnets 0).Subnet }}' 2>/dev/null
}

proxy_ip_for_subnet() {
    local prefix

    prefix="${1%/*}"
    printf '%s.2\n' "${prefix%.*}"
}

proxy_internal_subnet() {
    local attempt hash offset octet

    attempt="${1:-0}"
    hash="${PROJECT_HASH-}"
    offset=$(jailbox_project_hash_port_offset "$hash") || return 1
    # Stride 7 is coprime with 200, so successive attempts visit distinct
    # octets across the 10.240.{1..200}.0/24 candidate space.
    octet=$((1 + (offset + attempt * 7) % 200))
    printf '10.240.%s.0/24\n' "$octet"
}

proxy_internal_ip() {
    proxy_ip_for_subnet "$(proxy_internal_subnet)"
}

# Read-only engine checks against OBSERVED_* and requested policy. Refreshes
# NETWORK_STATE and SSH proxy settings; does not create, reconnect, or repair
# networks. Failed observation and incompatible dependencies refuse reuse.
inspect_network_compatibility() {
    local subnet result
    initialize_network_state
    result=$(core_tool network-policy "$CONTAINER_NAME" "$PROXY_NAME" "$NETWORK_NAME" <<< "$RESOURCE_SNAPSHOT") || return 1
    case "$result" in
        'ok '*) subnet=${result#ok } ;;
        'refuse '*) refuse_sandbox "${result#refuse }" ;;
        *) die 'invalid network compatibility result' ;;
    esac
    if [ -n "${EGRESS_ALLOW[*]-}" ]; then
        NETWORK_STATE[selected_network]="${NETWORK_NAME}-internal"
        NETWORK_STATE[internal_network]="${NETWORK_NAME}-internal"
        NETWORK_STATE[filter_file]="$SSH_DIR/tinyproxy-filter"
        NETWORK_STATE[proxy_conf_file]="$SSH_DIR/tinyproxy.conf"
        if observed_resource_present "network:${NETWORK_NAME}-internal"; then
            [[ -n "$subnet" ]] || die 'could not inspect internal subnet'
            NETWORK_STATE[proxy_url]="http://$(proxy_ip_for_subnet "$subnet"):8888"
            configure_proxy_env
        fi
    else
        NETWORK_STATE[selected_network]="$NETWORK_NAME"
        [ "$OBSERVED_PROXY_STATE" = absent ] || refuse_sandbox 'proxy container exists outside requested egress mode'
    fi
    if [ "$OBSERVED_DEV_STATE" != absent ] || [ "$OBSERVED_PROXY_STATE" != absent ]; then
        observed_resource_present "network:${NETWORK_STATE[selected_network]}" || refuse_sandbox 'required network is missing beneath a surviving container'
        if [ -n "${EGRESS_ALLOW[*]-}" ]; then
            observed_resource_present "network:${NETWORK_NAME}-external" || refuse_sandbox 'external proxy network is missing beneath a surviving container'
        fi
    fi
}
