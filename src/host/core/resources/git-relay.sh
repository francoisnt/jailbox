# Git relay: the sandbox clone, host remote mirrors and the host review remote.
# The private jailbox-core operations own Git; this module owns launch state.

GIT_RELAY_ACTIVE=false
GIT_RELAY_DIR=''
GIT_RELAY_GIT=''

initialize_git_relay_state() {
    GIT_RELAY_ACTIVE=false
    GIT_RELAY_GIT=''
    GIT_RELAY_DIR=''
    [[ -z "${SSH_DIR:-}" ]] || GIT_RELAY_DIR="$SSH_DIR/git-relay"
}

# Decide whether the relay applies. Off keeps the project mount; a project
# outside any Git checkout has nothing to relay. Layout errors fail here.
detect_git_relay() {
    local git='' result probe=0
    GIT_RELAY_ACTIVE=false
    GIT_RELAY_GIT=''
    [[ "$GIT_RELAY" != off ]] || return 0
    git_checkout_marker_exists || probe=$?
    case "$probe" in
        0) ;;
        1) return 0 ;;
        *) die 'could not inspect project Git checkout; set GIT_RELAY=off to use the project mount without a relay' ;;
    esac
    if git=$(type -P git); then
        git=$(realpath -- "$git") || return 1
    fi
    result=$(core_tool git-detect "$PROJECT_DIR" "$git") || return 1
    case "$result" in
        none) return 0 ;;
        relay) ;;
        *) die 'invalid Git relay detection result' ;;
    esac
    GIT_RELAY_GIT=$git
    GIT_RELAY_ACTIVE=true
}

# A non-Git project does not need a Git executable or a core helper call.
# Distinguish an unobservable ancestor from an absent marker.
git_checkout_marker_exists() {
    local dir=$PROJECT_DIR
    while :; do
        [[ -d "$dir" && -x "$dir" ]] || return 2
        [[ ! -e "$dir/.git" && ! -L "$dir/.git" ]] || return 0
        [[ "$dir" != / ]] || return 1
        dir=${dir%/*}
        dir=${dir:-/}
    done
}

# Finalized sandbox mounts, as the protection check reads them.
git_relay_policy_records() {
    local path root=true
    [[ -z "${WRITABLE_PATHS[*]-}" ]] || root=false
    printf 'root\t%s\n' "$root"
    for path in "${EFFECTIVE_READONLY_PATHS[@]}"; do printf 'ro\t%s\n' "$path"; done
    for path in "${EFFECTIVE_WRITABLE_PATHS[@]}"; do printf 'rw\t%s\n' "$path"; done
    for path in "${EFFECTIVE_HIDDEN_PATHS[@]}"; do printf 'hidden\t%s\n' "$path"; done
}

# Launch-only preparation, while no sandbox container exists. Launch rollback
# owns a relay directory or clone this launch created; an existing clone is
# preserved with its uncommitted work.
prepare_git_relay() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    assert_project_path_policy_ready || return 1
    if project_path_covered_by .git/config "${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}"; then
        die 'Git relay needs writable clone .git/config; remove its explicit protection or set GIT_RELAY=off'
    fi
    local records new_relay=false
    if [[ ! -e "$GIT_RELAY_DIR" && ! -L "$GIT_RELAY_DIR" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR"
        mkdir -m 700 -- "$GIT_RELAY_DIR" || return 1
        new_relay=true
    fi
    if [[ ! -e "$GIT_RELAY_DIR/clone" && ! -L "$GIT_RELAY_DIR/clone" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR/clone"
    fi
    core_tool git-clone "$GIT_RELAY_DIR" "$GIT_RELAY_GIT" "$PROJECT_DIR" || return 1
    records=$(git_relay_policy_records) || return 1
    # A retained clone can acquire its first review remote on this launch.
    # Record that attempt independently; the existing clone is not rollback
    # inventory. A new relay directory already owns its entire registration.
    if [[ "$new_relay" = false && ! -e "$GIT_RELAY_DIR/review-registration" &&
        ! -L "$GIT_RELAY_DIR/review-registration" ]]; then
        record_launch_host_path_attempt "$GIT_RELAY_DIR/review-registration"
    fi
    core_tool git-prepare "$GIT_RELAY_DIR" "$GIT_RELAY_GIT" "$PROJECT_DIR" "$PROJECT_HASH" "$GIT_RELAY" \
        "$GIT_RELAY_PROJECT_CONFIG" "$CONTAINER_NAME" "$SSH_CONFIG" "$SSHD_RUNTIME_DIR" \
        "$SCRIPT_DIR/libexec/jailbox-core" "${GIT_RELAY_ALLOW[@]}" <<< "$records" || return 1
    prepare_git_relay_mount_points || return 1
    warn_git_remote_helper_path
}

# Run native Git only inside the new sandbox, with its final mount policy in
# effect. Never interpret the writable clone's configuration on the host.
sync_git_relay_config() {
    [[ "$GIT_RELAY_ACTIVE" = true ]] || return 0
    local helper
    helper=$(container_helper_command) || return 1
    validation_ssh "$helper git-config" ||
        die 'could not synchronize sandbox Git remotes; check the clone .git/config and its path protections'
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

# Bind mounts need their mount points. Create missing ones in the clone with
# the host path's type, refusing symlinks the sandbox may have left.
prepare_git_relay_mount_points() {
    local path type
    for path in "${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}"; do
        if [[ "$path" = .git ]]; then
            # A linked host worktree has a .git file, but its independent
            # sandbox clone always has a real Git directory. Missing clone
            # metadata is not a cache and must not be recreated silently.
            [[ -d "$GIT_RELAY_DIR/clone/.git" && ! -L "$GIT_RELAY_DIR/clone/.git" ]] ||
                die 'the sandbox Git clone has missing or invalid metadata; recover it or run jailbox --clean'
            type=directory
        else
            type=$(project_path_type "$PROJECT_DIR/$path") || return 1
        fi
        ensure_git_relay_mount_point "$path" "$type" || return 1
    done
}

ensure_git_relay_mount_point() {
    local relative=$1 type=$2 current="$GIT_RELAY_DIR/clone" component index=0
    local -a components
    IFS='/' read -ra components <<< "$relative"
    for component in "${components[@]}"; do
        index=$((index + 1))
        current+="/$component"
        if [[ -L "$current" ]]; then
            die "the sandbox Git clone has a symlink at protected path '$relative'; remove it inside the sandbox clone or run jailbox --clean"
        fi
        if ((index < ${#components[@]})); then
            if [[ ! -e "$current" ]]; then
                mkdir -- "$current" || return 1
            elif [[ ! -d "$current" ]]; then
                die "the sandbox Git clone has a file where protected path '$relative' needs a directory"
            fi
        elif [[ ! -e "$current" ]]; then
            if [[ "$type" = directory ]]; then
                mkdir -- "$current" || return 1
            else
                : > "$current" || return 1
            fi
        fi
    done
    if [[ "$type" = directory ]]; then
        [[ -d "$current" ]] || die "the sandbox Git clone needs a directory at protected path '$relative'"
    else
        [[ -f "$current" ]] || die "the sandbox Git clone needs a regular file at protected path '$relative'"
    fi
}

# Mount sources. Launch inputs always come from the host project; with the
# relay, every other project path comes from the clone.
project_root_mount_source() {
    if [[ "$GIT_RELAY_ACTIVE" = true ]]; then
        printf '%s\n' "$GIT_RELAY_DIR/clone"
    else
        printf '%s\n' "$PROJECT_DIR"
    fi
}

project_path_mount_source() {
    if [[ "$GIT_RELAY_ACTIVE" = true ]] && ! project_path_in_list "$1" "${EFFECTIVE_HOST_INPUT_PATHS[@]}"; then
        printf '%s\n' "$GIT_RELAY_DIR/clone/$1"
    else
        printf '%s\n' "$PROJECT_DIR/$1"
    fi
}

# --clean removes the host review remote before deleting relay state.
remove_git_relay_review() {
    local relay="$SSH_DIR/git-relay"
    [[ -e "$relay" || -L "$relay" ]] || return 0
    printf 'Warning: --clean also deletes the sandbox Git clone, including uncommitted work and unpublished commits in it.\n' >&2
    core_tool git-clean "$relay"
}
