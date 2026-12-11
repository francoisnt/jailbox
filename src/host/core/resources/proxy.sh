# resources — proxy

validate_proxy_ready() {
    [ -n "${EGRESS_ALLOW[*]-}" ] || return 0
    local ip response denied gateway checks status=0
    denied=$(proxy_denied_test_host)
    ip=${NETWORK_STATE[proxy_url]#http://}; ip=${ip%:8888}
    gateway=$RESOURCE_PROXY_GATEWAY
    [[ "$gateway" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]] || refuse_sandbox 'proxy external gateway is missing or invalid'
    # Compare the kernel default route to the external attachment, then require
    # a 403 from the proxy's own internal address. These distinguish local
    # routing and policy failures from an outage upstream, even with dev stopped.
    if [[ ! -f "$SCRIPT_DIR/container/checks/proxy-route.awk" || ! -r "$SCRIPT_DIR/container/checks/proxy-route.awk" ||
          ! -f "$SCRIPT_DIR/container/checks/proxy-readiness.sh" ]] ||
        ! checks=$(< "$SCRIPT_DIR/container/checks/proxy-readiness.sh"); then
        refuse_local_validation 'could not read local proxy validation payload; repair the jailbox installation before retrying'
        return 1
    fi
    response=$(
        rc=0
        podman exec -i -e "EXPECTED_GATEWAY=$gateway" "$PROXY_NAME" sh -c "$checks" sh "$ip" "$denied" \
            < "$SCRIPT_DIR/container/checks/proxy-route.awk" || rc=$?
        printf '.'
        exit "$rc"
    ) || status=$?
    if [[ "$status" != 0 ]]; then
        [[ "$response" = $'route-ok\n'* ]] || refuse_sandbox 'proxy external default route is not ready'
        refuse_sandbox 'proxy readiness probe failed'
    fi
    case "$response" in
        $'route-ok\ndenied\n.') ;;
        $'route-ok\nallowlist-failed\n.') refuse_sandbox 'proxy did not demonstrate allowlist denial' ;;
        $'route-ok\n'*) refuse_sandbox 'proxy readiness probe failed' ;;
        *) refuse_sandbox 'proxy external default route is not ready' ;;
    esac
}

validate_egress_session() {
    local phase=${1:-preflight} result denied attempt attempts=1 request_timeout=8
    local -a checks=() tail=()
    denied=$(proxy_denied_test_host)
    # A newly started proxy may pass its local probe before dev can reach it.
    # A recreated proxy keeps its IP but changes MAC, and a surviving dev
    # container can temporarily retain the old ARP mapping. Allow about a minute
    # only after starting the proxy, without changing network state.
    if [ "${OBSERVED_PROXY_STATE:-running}" != running ]; then
        attempts=16
        request_timeout=3
    fi
    if [[ "$phase" = launch ]]; then
        checks+=(downloader 2 check-enable "${NETWORK_STATE[proxy_url]}")
        tail=(upstream 2 "${NETWORK_STATE[proxy_url]}" "${EGRESS_ALLOW[0]}")
    elif [[ "$phase" = attach ]]; then
        tail=(downloader 2 check-enable "${NETWORK_STATE[proxy_url]}")
    fi
    for ((attempt = 1; attempt <= attempts; attempt++)); do
        result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" "${checks[@]}" \
            denial 3 "${NETWORK_STATE[proxy_url]}" "$denied" "$request_timeout" "${tail[@]}") || return 1
        case "$result" in
            ok) return 0 ;;
            'downloader '*) refuse_downloader_sync 'managed downloader settings are not synchronized' ;;
            'denial policy') refuse_sandbox 'proxy allowed a host outside the allowlist' ;;
            'denial exit 7'|'denial exit 28') ;; # Only retry unreachable/refused connections or timeouts.
            'upstream unavailable')
                printf 'Warning: upstream availability for %s was not verified; local proxy policy/readiness checks passed.\n' "${EGRESS_ALLOW[0]}" >&2
                return 0 ;;
            'upstream invalid') refuse_sandbox 'invalid SSH response for upstream availability check' ;;
            *) break ;;
        esac
        [ "$attempt" -lt "$attempts" ] || break
        checks=()
        printf 'Waiting for development-to-proxy connectivity (%s/%s)...\n' "$attempt" "$attempts" >&2
        sleep 1
    done
    refuse_sandbox 'proxy transport failed; policy denial is unverified'
}

proxy_denied_test_host() {
    local candidate host matched attempt=0
    while :; do
        candidate="jailbox-egress-denied-$attempt.invalid"
        matched=false
        for host in "${EGRESS_ALLOW[@]}"; do
            host=${host,,}
            if [[ "$candidate" = "$host" || "$candidate" = *."$host" ]]; then matched=true; break; fi
        done
        if [ "$matched" = false ]; then printf '%s\n' "$candidate"; return 0; fi
        attempt=$((attempt + 1))
    done
}

effective_egress_allowlist() {
    # shellcheck disable=SC2178 # Nameref to the caller-owned array.
    local -n allowlist_result="$1"
    local sorted_hosts
    local hosts=("${EGRESS_ALLOW[@]}")

    allowlist_result=()
    [ -n "${EGRESS_ALLOW[*]-}" ] || return 0

    # Match the digest's set semantics: validated hosts contain no newlines.
    # Capture the producer status before publishing the array to the caller.
    sorted_hosts=$(printf '%s\n' "${hosts[@]}" | LC_ALL=C sort -u) || return 1
    # shellcheck disable=SC2034 # Output is read through the caller name.
    mapfile -t allowlist_result <<< "$sorted_hosts"
}

tinyproxy_escape_host() {
    printf '%s\n' "$1" | sed 's/\./\\./g'
}

render_tinyproxy_filter() {
    local filter_file="$1" parent
    shift
    parent=$(dirname "$filter_file") || return 1
    mkdir -p "$parent" || return 1
    print_tinyproxy_filter "$@" > "$filter_file" || return 1
    # Public policy must be readable by the unprivileged proxy user.
    chmod 644 "$filter_file"
}

# Rendered copy of the packaged tinyproxy.conf plus a launch-time client ACL.
# Without Allow lines tinyproxy accepts any client that can reach port 8888.
render_tinyproxy_conf() {
    local conf_file="$1" subnet="$2" parent
    parent=$(dirname "$conf_file") || return 1
    mkdir -p "$parent" || return 1
    print_tinyproxy_conf "$subnet" > "$conf_file" || return 1
    chmod 644 "$conf_file"
}

prepare_proxy_files() {
    local path
    validate_ssh_state_path || return 1
    if [ ! -d "$SSH_DIR" ]; then
        record_launch_host_path_attempt "$SSH_DIR"
        # New parent directories are private too; leave existing parents unchanged.
        (umask 077; mkdir -p -- "$SSH_DIR") || return 1
    fi
    validate_ssh_file "$SSH_DIR" 700 directory || die 'unsafe runtime directory metadata'
    for path in "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}"; do
        if [ -e "$path" ] || [ -L "$path" ]; then
            [[ -f "$path" && ! -L "$path" ]] || die "unsafe proxy configuration path '$path'"
        else
            record_launch_host_path_attempt "$path"
        fi
    done
}

print_tinyproxy_filter() {
    local host escaped
    # Two patterns per domain: exact match and subdomain match. The grouped
    # anchor in (^|\.)domain$ is not honoured by musl's POSIX ERE implementation.
    for host in "$@"; do
        escaped=$(tinyproxy_escape_host "$host") || return 1
        printf '^%s$\n\\.%s$\n' "$escaped" "$escaped" || return 1
    done
}

print_tinyproxy_conf() {
    cat "$SCRIPT_DIR/container/tinyproxy/tinyproxy.conf" || return 1
    printf '\n# Rendered at launch: only the internal jailbox network may use the proxy.\nAllow %s\n' "$1"
}

validate_proxy_configuration() {
    local subnet expected_filter expected_conf
    local effective=()
    effective_egress_allowlist effective || return 1
    subnet=${RESOURCE_DETAIL[network:${NETWORK_NAME}-internal]-}
    [[ -n "$subnet" ]] || die 'could not inspect proxy subnet'
    if ! validate_ssh_file "${NETWORK_STATE[filter_file]}" 644 file ||
        ! validate_ssh_file "${NETWORK_STATE[proxy_conf_file]}" 644 file; then
        refuse_sandbox 'unsafe proxy configuration files'
    fi
    expected_filter=$(print_tinyproxy_filter "${effective[@]}" && printf '.') || die 'could not render expected proxy filter'
    expected_conf=$(print_tinyproxy_conf "$subnet" && printf '.') || die 'could not read or render expected proxy configuration'
    if ! cmp -s "${NETWORK_STATE[filter_file]}" <(printf '%s' "${expected_filter%.}") ||
        ! cmp -s "${NETWORK_STATE[proxy_conf_file]}" <(printf '%s' "${expected_conf%.}"); then
        refuse_sandbox 'proxy configuration differs from requested policy'
    fi
    compatibility_result container-policy "$PROXY_NAME" '' '' '' proxy \
        "${NETWORK_STATE[filter_file]}" "${NETWORK_STATE[proxy_conf_file]}"
}

start_proxy_container() {
    local internal_net="$1" external_net="$2" proxy_internal_ip="$3"
    echo "🔒 Starting egress proxy ($4 allowed hosts)..."
    # Attach both networks at creation so external_net owns the default
    # route. Never reconnect a surviving container to repair attachments.
    podman run -d \
        --name "$PROXY_NAME" \
        "${CONFIG_DIGEST_LABEL_ARGS[@]}" \
        --network "$external_net" \
        --network "$internal_net:ip=$proxy_internal_ip" \
        --user tinyproxy \
        --read-only \
        --tmpfs /tmp:rw,noexec,nosuid,nodev \
        --tmpfs /run:rw,noexec,nosuid,nodev \
        --cap-drop=ALL \
        --security-opt=no-new-privileges \
        -v "${NETWORK_STATE[filter_file]}:/etc/tinyproxy/filter:ro,Z" \
        -v "${NETWORK_STATE[proxy_conf_file]}:/etc/tinyproxy/tinyproxy.conf:ro,Z" \
        "$PROXY_IMAGE" || return 1
}
