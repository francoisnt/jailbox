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

retire_forwarding() {
    local state
    state=$(core_tool resource forwarding-state "$SSH_DIR" retire false) || return 1
    case "$state" in
        retire) core_tool retire "$SSH_DIR/forwarding" || return 1 ;;
        absent) ;;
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
    home=$(core_tool inventory storage "$VOLUME_NAME") || return 1
    core_tool storage "$home" <<< "$FORWARD_MANIFEST"
}

forwarding_container_identity() {
    core_tool resource ssh-receipt "$SSH_GENERATION_DIR"
}

start_forwarding() {
    local generation mounts
    generation=$(forwarding_container_identity) || return 1
    mounts=$(core_tool inventory mounts "$CONTAINER_NAME") || return 1
    core_tool start "$SSH_DIR/forwarding" "$generation" "$SSH_CONFIG" "$CONTAINER_NAME" <<< "$mounts" || return 1
    core_tool wait-forwarding "$SSH_DIR/forwarding" "$generation" "$SSH_CONFIG" "$CONTAINER_NAME" ||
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
    local state
    FORWARD_RECOVERY=false
    FORWARD_PENDING_PROOF=()
    state=$(core_tool resource forwarding-state "$SSH_DIR" "$OBSERVED_DEV_STATE" "$GIT_RELAY_ACTIVE") || return 1
    case "$state" in
        absent) return 0 ;;
        orphaned) refuse_sandbox 'orphaned host forwarding state' ;;
        recover)
            core_tool recovery-plan "$SSH_DIR/forwarding" "$GIT_RELAY_GIT" "$PROJECT_DIR" ||
                refuse_sandbox 'host forwarding is unavailable for the current container generation'
            FORWARD_RECOVERY=true ;;
        check) require_forwarding_health "${1:-}" || refuse_forwarding_attachment ;;
        *) refuse_sandbox 'host forwarding is unavailable for the current container generation' ;;
    esac
}

refuse_forwarding_attachment() {
    refuse_sandbox 'host forwarding is unavailable for the current container generation and may be reconnecting. Retry first. If it stays unavailable, recreate the sandbox'
}

recover_forwarding() {
    [[ "$FORWARD_RECOVERY" = true ]] || return 0
    core_tool retire "$SSH_DIR/forwarding" || return 1
    core_tool git-quiesce "$SSH_DIR/git-relay" || return 1
}
