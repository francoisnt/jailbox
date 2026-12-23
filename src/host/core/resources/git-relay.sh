# Git relay: the sandbox clone, host remote mirrors and the host review remote.
# The private jailbox-core operations own Git; this module owns launch state.

GIT_RELAY_ACTIVE=false
GIT_RELAY_DIR=''
GIT_RELAY_GIT=''
RELAY_LAUNCH_COMMIT=''
# Private jailbox-container git-config exit status.
GIT_RELAY_CONFIG_COLLISION_STATUS=3
initialize_git_relay_state() {
    GIT_RELAY_ACTIVE=false
    GIT_RELAY_GIT=''
    RELAY_LAUNCH_COMMIT=''
    GIT_RELAY_DIR=''
    [[ -z "${SSH_DIR:-}" ]] || GIT_RELAY_DIR="$SSH_DIR/git-relay"
}

quiesce_git_relay() {
    local relay="$SSH_DIR/git-relay"
    if [[ -e "$relay" || -L "$relay" ]]; then
        core_tool git-quiesce "$relay" || return 1
    fi
}

# Decide whether the relay applies. Off keeps the project mount; a project
# outside any Git checkout has nothing to relay. Layout errors fail here.
detect_git_relay() {
    GIT_RELAY_ACTIVE=false
    GIT_RELAY_GIT=''
    [[ "$GIT_RELAY" != off ]] || return 0
    GIT_RELAY_GIT=$(core_tool git-detect "$PROJECT_DIR") || return 1
    case "$GIT_RELAY_GIT" in
        none) GIT_RELAY_GIT='' ;;
        /*) GIT_RELAY_ACTIVE=true ;;
        *) die 'invalid Git relay detection result' ;;
    esac
}

# Hidden launch inputs are checked in both Git modes, including reuse.
# Non-Git projects require no Git executable or inspection. Filesystem and
# overlap rules are checked by project-policy finalization before mutation.
validate_hidden_git_paths() {
    [[ -n "${HIDDEN_PATHS[*]-}" ]] || return 0
    core_tool git-hidden "$PROJECT_DIR" "${GIT_RELAY_GIT:-}" "${HIDDEN_PATHS[@]}"
}

inspect_git_launch_scope() {
    local existing=''
    [[ "$1" = absent ]] || existing=$GIT_RELAY_DIR
    core_tool git-scope "$PROJECT_DIR" "$GIT_RELAY_GIT" "$GIT_RELAY_PROJECT_CONFIG" "$GIT_RELAY" "$existing"
}

validate_git_relay_remotes() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    core_tool git-validate-remotes "$PROJECT_DIR" "$GIT_RELAY_GIT"
}

# Launch-only preparation, while no sandbox container exists. Launch rollback
# owns a relay directory or clone this launch created; an existing clone is
# preserved with its uncommitted work.
prepare_git_relay() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    assert_project_path_policy_ready || return 1
    local new_relay=false
    if [[ ! -e "$GIT_RELAY_DIR" && ! -L "$GIT_RELAY_DIR" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR"
        mkdir -m 700 -- "$GIT_RELAY_DIR" || return 1
        new_relay=true
    fi
    if [[ ! -e "$GIT_RELAY_DIR/clone" && ! -L "$GIT_RELAY_DIR/clone" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR/clone"
    fi
    core_tool git-clone "$GIT_RELAY_DIR" "$GIT_RELAY_GIT" "$PROJECT_DIR" "${HIDDEN_PATHS[@]}" || return 1
    # A retained clone can acquire its first review remote on this launch.
    # Record that attempt independently; the existing clone is not rollback
    # inventory. A new relay directory already owns its entire registration.
    if [[ "$new_relay" = false && ! -e "$GIT_RELAY_DIR/review-registration" &&
        ! -L "$GIT_RELAY_DIR/review-registration" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR/review-registration"
    fi
    RELAY_LAUNCH_COMMIT=$(JAILBOX_LAUNCH_GIT_SCOPE="${1:-}" core_tool git-prepare "$GIT_RELAY_DIR" "$GIT_RELAY_GIT" "$PROJECT_DIR" "$PROJECT_HASH" "$GIT_RELAY" \
        "$GIT_RELAY_PROJECT_CONFIG" "$CONTAINER_NAME" "$SSH_CONFIG" "$SSHD_RUNTIME_DIR" \
        "$SCRIPT_DIR/libexec/jailbox-core" "${GIT_RELAY_ALLOW[@]}" <<< "$RELAY_POLICY_RECORDS") || return 1
    warn_git_remote_helper_path
}

# Run native Git only inside the new sandbox, with its final mount policy in
# effect. Never interpret the writable clone's configuration on the host.
sync_git_relay_config() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    core_tool resource relay-session "$SSH_CONFIG" "$CONTAINER_NAME" git-config
}

report_check_remote_collision_recovery() {
    printf "On the host, open '%s' in a text editor.\n" "$GIT_RELAY_DIR/clone/.git/config" >&2
    printf '%s\n' \
        'Rename or remove the [remote "jailbox-check"] section there, or in the included Git config file that defines it.' \
        "$RELAUNCH_GUIDANCE" >&2
}

# Host Git finds the review remote's helper on its own PATH.
warn_git_remote_helper_path() {
    local found expected
    expected=$(realpath -- "$SCRIPT_DIR/libexec/jailbox-core") || return 1
    if found=$(type -P git-remote-jailbox) && [[ "$(realpath -- "$found" 2>/dev/null)" = "$expected" ]]; then
        return 0
    fi
    printf "Warning: git-remote-jailbox is not on PATH, so host Git cannot fetch the jailbox remote. Install jailbox with its installer, or add a directory containing a git-remote-jailbox link to %s to PATH.\n" "$expected" >&2
}

# New and resumed containers apply the rules in jailbox-start. Apply them
# again on running reuse and if a home setup script may have changed files.
reconcile_clone_permissions() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    if core_tool resource relay-session "$SSH_CONFIG" "$CONTAINER_NAME" reconcile-permissions; then
        return 0
    fi
    printf 'Warning: could not reconcile sandbox project file permissions.\n' >&2 || true
}

# All project mounts come from the same selected working tree.
project_root_mount_source() {
    if [[ "$GIT_RELAY_ACTIVE" = true ]]; then
        printf '%s\n' "$GIT_RELAY_DIR/clone"
    else
        printf '%s\n' "$PROJECT_DIR"
    fi
}

# --clean removes the host review remote and retires the launch before
# deleting relay state.
remove_git_relay_review() {
    local relay="$SSH_DIR/git-relay"
    [[ -e "$relay" || -L "$relay" ]] || return 0
    core_tool git-clean "$relay" --retire-launch
}
