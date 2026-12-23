# Git relay transport over the reverse SSH socket.
FORWARD_MANIFEST=''
FORWARD_RECOVERY=false
FORWARD_PENDING_PROOF=()

validate_forwarding_installation() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    local program="$SCRIPT_DIR/libexec/jailbox-core" resolved
    require_private_program "$program" || return 1
    resolved=$(realpath -- "$program") || return 1
    if [[ "$SCRIPT_DIR/" = "$PROJECT_DIR/"* || "$resolved" = "$PROJECT_DIR/"* ]]; then
        die 'the jailbox installation must be outside the forwarded project tree'
    fi
}

prepare_forwarding() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    FORWARD_MANIFEST=$(core_tool describe "$PROJECT_DIR" "$SCRIPT_DIR" "$GIT_RELAY_GIT") || return 1
}

# 0 present, 1 absent, 2 unobservable. Test directory access before an
# existence check can mistake an inaccessible state path for absence.
forwarding_state_present() {
    local dir="$SSH_DIR"
    validate_ssh_state_path || return 2
    while [[ "$dir" != / ]]; do
        if [[ -d "$dir" && ( ! -r "$dir" || ! -x "$dir" ) ]]; then
            printf 'Error: could not inspect host forwarding state.\n' >&2
            return 2
        fi
        dir=${dir%/*}
        dir=${dir:-/}
    done
    [[ -e "$SSH_DIR/forwarding" || -L "$SSH_DIR/forwarding" ]]
}

retire_forwarding() {
    local probe=0
    forwarding_state_present || probe=$?
    case "$probe" in
        0) core_tool retire "$SSH_DIR/forwarding" || return 1 ;;
        1) ;;
        *) return 1 ;;
    esac
    # Retired workers may have left a Git supervisor draining its children.
    # The admission lock survives the worker, but is never inherited by Git.
    quiesce_git_relay
}

publish_forwarding() {
    assert_project_path_policy_ready || return 1
    core_tool publish "$PROJECT_DIR" "$SSH_DIR/forwarding" "$GIT_RELAY_GIT" <<< "$FORWARD_MANIFEST"
}

validate_forwarding_home_storage() {
    local home
    home=$(podman volume inspect "$VOLUME_NAME" --format '{{.Mountpoint}}') || return 1
    core_tool storage "$home" <<< "$FORWARD_MANIFEST"
}

forwarding_container_identity() {
    local generation
    validate_ssh_receipt || return 1
    generation=$(< "$SSH_GENERATION_DIR/container-id") || return 1
    [[ "$generation" =~ ^[a-f0-9]{64}$ ]] || return 1
    printf '%s\n' "$generation"
}

forwarding_ssh() {
    ssh -F "$SSH_CONFIG" -T -o ConnectTimeout=3 -o ServerAliveInterval=2 \
        -o ServerAliveCountMax=2 "$CONTAINER_NAME" "$@"
}

probe_forwarding() {
    local generation=$1 response challenge expected result helper
    response=$(core_tool check "$SSH_DIR/forwarding" "$generation") || return 1
    read -r challenge expected <<< "$response"
    is_config_digest_value "$challenge" && is_config_digest_value "$expected" || return 1
    # A fresh challenge proves the remote socket reaches this host service.
    helper=$(container_helper_command) || return 1
    result=$(forwarding_ssh "$helper probe $challenge" </dev/null) || return 1
    [[ "$result" = "$expected" ]]
}

start_forwarding() {
    local generation mounts attempt
    generation=$(forwarding_container_identity) || return 1
    mounts=$(podman container inspect "$CONTAINER_NAME" --format '{{json .Mounts}}') || return 1
    core_tool start "$SSH_DIR/forwarding" "$generation" "$SSH_CONFIG" "$CONTAINER_NAME" <<< "$mounts" || return 1
    for ((attempt = 0; attempt < 25; attempt++)); do
        if probe_forwarding "$generation" 2>/dev/null; then return 0; fi
        sleep 0.2
    done
    [[ ! -f "$SSH_DIR/forwarding/ssh.log" ]] || cat -- "$SSH_DIR/forwarding/ssh.log" >&2
    fail_sandbox_readiness 'host forwarding did not become ready'
}

require_forwarding_health() {
    local generation response challenge expected result
    local -a steps=()
    generation=$(forwarding_container_identity) || return 1
    response=$(core_tool check "$SSH_DIR/forwarding" "$generation") || return 1
    read -r challenge expected <<< "$response"
    is_config_digest_value "$challenge" && is_config_digest_value "$expected" || return 1
    steps=(proof 2 "$challenge" "$expected")
    if [[ ${1:-} = defer-proof ]]; then
        FORWARD_PENDING_PROOF=("${steps[@]}")
        return 0
    fi
    result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" "${steps[@]}") || return 1
    [[ "$result" = ok ]] || return 1
}

validate_forwarding_reuse() {
    local probe=0
    FORWARD_RECOVERY=false
    FORWARD_PENDING_PROOF=()
    forwarding_state_present || probe=$?
    [[ "$probe" -ne 2 ]] || return 1
    if [[ "$OBSERVED_DEV_STATE" = absent || "$GIT_RELAY_ACTIVE" != true ]]; then
        [[ "$probe" = 1 ]] || refuse_sandbox 'orphaned host forwarding state'
        return
    fi
    if [[ "$probe" = 0 && ( "$OBSERVED_DEV_STATE" = stopped || "$OBSERVED_DEV_STATE" = exited ) ]]; then
        core_tool recovery-plan "$SSH_DIR/forwarding" "$GIT_RELAY_GIT" "$PROJECT_DIR" ||
            refuse_sandbox 'host forwarding is unavailable for the current container generation'
        FORWARD_RECOVERY=true
        return 0
    fi
    if [[ "$OBSERVED_DEV_STATE" != running || "$probe" != 0 ]]; then
        refuse_sandbox 'host forwarding is unavailable for the current container generation'
    elif ! require_forwarding_health "${1:-}"; then
        refuse_forwarding_attachment
    fi
}

refuse_forwarding_attachment() {
    refuse_sandbox 'host forwarding is unavailable for the current container generation and may be reconnecting. Retry first. If it stays unavailable, recreate the sandbox'
}

recover_forwarding() {
    [[ "$FORWARD_RECOVERY" = true ]] || return 0
    core_tool retire "$SSH_DIR/forwarding" || return 1
    core_tool git-quiesce "$SSH_DIR/git-relay" || return 1
}
