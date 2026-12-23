# SSH key/config generation and readiness waiting.

SSH_DIR=""
LOCAL_PORT=""
SSH_CONFIG=""
KNOWN_HOSTS=""
KEY_FILE=""
SSHD_RUNTIME_DIR=""
SSH_GENERATION_DIR=""


encode_ssh_command() {
    core_tool encode "$@"
}

exec_ssh_command() {
    # The frame has a shell-safe alphabet. Stdin is exclusively command data.
    local helper
    helper=$(container_helper_command) || return 1
    exec ssh -F "$SSH_CONFIG" -T "$CONTAINER_NAME" "$helper exec $REMOTE_PATH $1"
}

# Session checks use one SSH batch, including any pending forwarding proof.
validation_result() {
    case "$1" in
        ok) return 0 ;;
        proof) refuse_forwarding_attachment ;;
        'refuse '*) refuse_sandbox "${1#refuse }" ;;
        'local '*) refuse_local_validation "${1#local }" ;;
        'downloader '*) refuse_downloader_sync "${1#downloader }" ;;
        *) die 'invalid validation reply' ;;
    esac
    return 1
}

validate_development_session() {
    assert_project_path_policy_ready || return 1
    local mode=$1 result proxy='' source=''
    shift
    if [[ "$mode" != mounts && -n "${EGRESS_ALLOW[*]-}" ]]; then proxy=${NETWORK_STATE[proxy_url]}; fi
    if [[ -n "${EFFECTIVE_HIDDEN_PATHS[*]-}" ]]; then source=$(project_root_mount_source) || return 1; fi
    result=$(core_tool resource session "$SSH_CONFIG" "$CONTAINER_NAME" \
        "$SCRIPT_DIR/container/checks/validate-session.sh" "$mode" "$REMOTE_PATH" "$proxy" "$PROJECT_ROOT_WRITABLE" \
        "$source" "${PROJECT_DIR:-}" "${HOME_SETUP_SCRIPT:-}" "${SETUP_INPUT_SCRIPT:-}" \
        "${#EFFECTIVE_WRITABLE_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}" \
        "${#EFFECTIVE_HIDDEN_PATHS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}" \
        "${#EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_READONLY_PATHS[@]}" "$@") || return 1
    validation_result "$result"
}

initialize_ssh_state() {
    [[ -n "$PROJECT_STATE_ROOT" && -n "$PROJECT_HASH" ]] || \
        die "internal error: SSH state requires initialized project state"
    LOCAL_PORT=""
    SSH_DIR="$PROJECT_STATE_ROOT/projects/$PROJECT_HASH"
    SSH_GENERATION_DIR="$SSH_DIR/ssh-generation"
    SSH_CONFIG="$SSH_GENERATION_DIR/ssh_config"
    KNOWN_HOSTS="$SSH_GENERATION_DIR/known_hosts"
    KEY_FILE="$SSH_GENERATION_DIR/key"
    SSHD_RUNTIME_DIR="$SSH_GENERATION_DIR/server"
}

select_ssh_port() {
    LOCAL_PORT=$(core_tool select-ssh-port "$SSH_DIR")
}

require_resume_port_available() {
    local free
    free=$(core_tool check-ssh-port "$LOCAL_PORT") || return 1
    case "$free" in
        true) ;;
        false) refuse_sandbox "local SSH port $LOCAL_PORT is in use. Free the port and launch again to resume this container" ;;
        *) die 'invalid SSH port availability result' ;;
    esac
}

remember_ssh_port() {
    core_tool store-ssh-port "$SSH_DIR" "$LOCAL_PORT" ||
        printf 'Warning: could not store local SSH port %s; the sandbox is ready.\n' "$LOCAL_PORT" >&2
}

assert_ssh_state_initialized() {
    [[ -n "$SSH_DIR" && -n "$SSH_CONFIG" && -n "$KNOWN_HOSTS" &&
        -n "$KEY_FILE" && -n "$SSHD_RUNTIME_DIR" && -n "$SSH_GENERATION_DIR" ]] || \
        die "internal error: SSH state is not initialized"
}

SSH_STOP_GUIDANCE="Run 'jailbox stop'. It keeps persistent homes and deletes ephemeral homes"

ssh_state_error() {
    printf 'Error: SSH generation %s.%s\n' "$1" "${2:+ $2}" >&2
    return 1
}

validate_ssh_state_path() { core_tool resource state-path "$SSH_DIR"; }

ssh_generation_present() {
    local result
    # On inspection failure callers must try explicit cleanup or report survivors.
    result=$(core_tool resource ssh-present "$SSH_DIR") || return 0
    [[ "$result" != false ]]
}

require_ssh_generation_absent() {
    assert_ssh_state_initialized
    core_tool resource ssh-absent "$SSH_DIR"
}

remove_ssh_generation() {
    assert_ssh_state_initialized
    core_tool resource ssh-remove "$SSH_DIR"
}

ssh_credentials() {
    assert_ssh_state_initialized
    core_tool resource "$1" "$SSH_DIR" "$CONTAINER_NAME" "$LOCAL_PORT" "$MANAGED_USER" "${NETWORK_STATE[proxy_url]:-}"
}

create_ssh_generation() { ssh_credentials ssh-create; }
validate_ssh_generation() { ssh_credentials ssh-validate; }
validate_ssh_resume() { ssh_credentials ssh-resume <<< "$RESOURCE_SNAPSHOT"; }

validate_ssh_file() { core_tool resource file "$@"; }
print_ssh_config_instructions() { core_tool resource ssh-instructions "$SSH_CONFIG" "$CONTAINER_NAME"; }
wait_for_ssh() { core_tool resource ssh-wait "$SSH_CONFIG" "$CONTAINER_NAME"; }
