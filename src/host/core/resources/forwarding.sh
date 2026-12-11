# Project-bound host command forwarding. Core owns the snapshot and connection.

FORWARD_POLICY_FRAME=''
FORWARD_POLICY_DIGEST=''
FORWARD_POLICY_DESCRIPTION=''
FORWARD_RECOVERY=false
FORWARD_RECOVERY_TYPES=''
FORWARD_PENDING_PROOF=()
validate_forwarding_installation() {
    local program="$SCRIPT_DIR/libexec/jailbox-core" resolved
    require_private_program "$program" || return 1
    # The core entry paths check realpath before collecting forwarding policy.
    resolved=$(realpath -- "$program") || return 1
    if [[ "$SCRIPT_DIR/" = "$PROJECT_DIR/"* || "$resolved" = "$PROJECT_DIR/"* ]]; then
        die 'the jailbox installation must be outside the forwarded project tree'
    fi
}

resolve_forwarding_policy_path() {
    local relative hidden
    relative=$(check_configured_project_path "$HOST_COMMAND_POLICY" HOST_COMMAND_POLICY) || return 1
    [[ -f "$PROJECT_DIR/$relative" && -r "$PROJECT_DIR/$relative" ]] ||
        die "HOST_COMMAND_POLICY must be a readable regular file: $relative"
    for hidden in "$@"; do
        if project_paths_overlap "$relative" "$hidden"; then
            die "HOST_COMMAND_POLICY path '$relative' conflicts with HIDDEN_PATHS path '$hidden'"
        fi
    done
    printf '%s\n' "$relative"
}

# The Git relay reuses the forwarding service. Without a host command policy
# the service starts with an empty policy, which forwards no commands.
forwarding_enabled() {
    [[ -n "${HOST_COMMAND_POLICY:-}" || "${GIT_RELAY_ACTIVE:-false}" = true ]]
}

capture_forwarding_policy() {
    FORWARD_POLICY_FRAME=''
    FORWARD_POLICY_DIGEST=''
    FORWARD_RECOVERY=false
    FORWARD_RECOVERY_TYPES=''
    if [[ "${GIT_RELAY_ACTIVE:-false}" = true && -n "${HOST_COMMAND_POLICY:-}" ]]; then
        die 'HOST_COMMAND_POLICY requires an inactive Git relay; remove the policy or set GIT_RELAY=off'
    fi
    forwarding_enabled || return 0
    # Unlike the core program's own check, this one also runs when an existing
    # sandbox is reused.
    validate_forwarding_installation || return 1
    if [[ -n "${HOST_COMMAND_POLICY:-}" ]]; then
        resolve_forwarding_policy_path "${HIDDEN_PATHS[@]}" >/dev/null || return 1
        FORWARD_POLICY_FRAME=$(core_tool capture "$PROJECT_DIR" "$HOST_COMMAND_POLICY") || return 1
    fi
    FORWARD_POLICY_DIGEST=$(core_tool hash <<< "$FORWARD_POLICY_FRAME") || return 1
    is_config_digest_value "$FORWARD_POLICY_DIGEST" || return 1
}

describe_forwarding_policy() {
    forwarding_enabled || return 0
    local host_policy=false
    [[ -z "${HOST_COMMAND_POLICY:-}" ]] || host_policy=true
    FORWARD_POLICY_DESCRIPTION=$(core_tool describe "$PROJECT_DIR" "$SCRIPT_DIR" "${GIT_RELAY_GIT:-}" "$host_policy" <<< "$FORWARD_POLICY_FRAME") || return 1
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
    local relay="$SSH_DIR/git-relay"
    if [[ -e "$relay" || -L "$relay" ]]; then
        core_tool git-quiesce "$relay" || return 1
    fi
}

publish_forwarding_policy() {
    assert_project_path_policy_ready || return 1
    local operation=publish
    [[ "$FORWARD_RECOVERY" != true ]] || operation=republish
    core_tool "$operation" "$PROJECT_DIR" "$SSH_DIR/forwarding" "$SSHD_RUNTIME_DIR" "$FORWARD_POLICY_DIGEST" \
        "${EFFECTIVE_HIDDEN_PATHS[@]}" \
        <<< "$FORWARD_POLICY_FRAME"$'\n'"$FORWARD_POLICY_DESCRIPTION"
}

validate_forwarding_home_storage() {
    local home
    home=$(podman volume inspect "$VOLUME_NAME" --format '{{.Mountpoint}}') || return 1
    core_tool storage "$home" <<< "$FORWARD_POLICY_DESCRIPTION"
}

forwarding_container_identity() {
    local generation
    validate_ssh_receipt || return 1
    generation=$(< "$SSH_GENERATION_DIR/container-id") || return 1
    [[ "$generation" =~ ^[a-f0-9]{64}$ ]] || return 1
    printf '%s\n' "$generation"
}

run_forwarding_lookup() {
    [[ $# != 0 ]] || return 0
    local result
    result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" lookup "$#" "$@" login-lookup "$#" "$@") || return 1
    [[ "$result" = ok ]]
}

forwarding_lookup_names() {
    core_tool names "$SSH_DIR/forwarding"
}

check_forwarding_lookup() {
    local names
    local -a arguments=()
    names=$(forwarding_lookup_names) || return 1
    [[ -n "$names" ]] || return 0
    read -r -a arguments <<< "$names"
    run_forwarding_lookup "${arguments[@]}" || return 1
    inspect_forwarding_lookup "${arguments[@]}"
}

inspect_forwarding_lookup() {
    [[ $# != 0 ]] || return 0
    local checks
    checks=$(core_tool forwarding-lookup-script) || return 1
    podman exec "$CONTAINER_NAME" /bin/bash -c "$checks" bash "$@"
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
    check_forwarding_lookup || return 1
    core_tool start "$SSH_DIR/forwarding" "$generation" "$SSH_CONFIG" "$CONTAINER_NAME" <<< "$mounts" || return 1
    for ((attempt = 0; attempt < 25; attempt++)); do
        if probe_forwarding "$generation" 2>/dev/null; then return 0; fi
        sleep 0.2
    done
    [[ ! -f "$SSH_DIR/forwarding/ssh.log" ]] || cat -- "$SSH_DIR/forwarding/ssh.log" >&2
    fail_sandbox_readiness 'host forwarding did not become ready'
}

require_forwarding_health() {
    local generation response challenge expected names result
    local -a steps=() arguments=()
    generation=$(forwarding_container_identity) || return 1
    response=$(core_tool check "$SSH_DIR/forwarding" "$generation") || return 1
    read -r challenge expected <<< "$response"
    is_config_digest_value "$challenge" && is_config_digest_value "$expected" || return 1
    names=$(forwarding_lookup_names) || return 1
    steps=(proof 2 "$challenge" "$expected")
    # Without lookup names there is no intervening Podman check. Running
    # sandboxes can share this proof with read-only session validation.
    if [[ -n "$names" ]]; then
        read -r -a arguments <<< "$names"
        steps+=(lookup "${#arguments[@]}" "${arguments[@]}" login-lookup "${#arguments[@]}" "${arguments[@]}")
    elif [[ ${1:-} = defer-proof ]]; then
        FORWARD_PENDING_PROOF=("${steps[@]}")
        return 0
    fi
    result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" "${steps[@]}") || return 1
    [[ "$result" = ok ]] || return 1
    inspect_forwarding_lookup "${arguments[@]}"
}

validate_forwarding_reuse() {
    local probe=0
    FORWARD_PENDING_PROOF=()
    forwarding_state_present || probe=$?
    [[ "$probe" -ne 2 ]] || return 1
    if [[ "$OBSERVED_DEV_STATE" = absent ]] || ! forwarding_enabled; then
        [[ "$probe" = 1 ]] || refuse_sandbox 'orphaned host forwarding state'
        return
    fi
    if [[ "$probe" = 0 && ( "$OBSERVED_DEV_STATE" = stopped || "$OBSERVED_DEV_STATE" = exited ) &&
        -z "${HOST_COMMAND_POLICY:-}" ]]; then
        FORWARD_RECOVERY_TYPES=$(core_tool recovery-plan "$SSH_DIR/forwarding" false "${GIT_RELAY_GIT:-}" \
            "$PROJECT_DIR" "$FORWARD_POLICY_DIGEST") ||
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
    refuse_sandbox 'host forwarding is unavailable for the current container generation and may be reconnecting'
}

# Eligibility was established read-only before launch convergence. Retire
# the admission boundary before draining the previously active mechanisms.
recover_forwarding() {
    [[ "$FORWARD_RECOVERY" = true ]] || return 0
    core_tool retire "$SSH_DIR/forwarding" || return 1
    local -a types=()
    local kind
    read -r -a types <<< "$FORWARD_RECOVERY_TYPES"
    for kind in "${types[@]}"; do
        core_tool drain "$SSH_DIR" "$kind" || return 1
    done
}
