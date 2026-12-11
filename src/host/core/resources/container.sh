# Container observation, structure, mounts, and explicit start operations.

EFFECTIVE_READONLY_PATHS=()
EFFECTIVE_WRITABLE_PATHS=()
EFFECTIVE_HIDDEN_PATHS=()
PROJECT_ROOT_WRITABLE=true
RELAY_POLICY_RECORDS=''
PROJECT_POLICY_DECLARATIONS=''
PROJECT_PATH_POLICY_READY=false
PROJECT_MOUNT_INVENTORY_READY=false
PROJECT_MOUNTS=()
HIDDEN_MASK_OPTIONS=()
GITCONFIG_MOUNT=()
ROOTFS_FLAG=()

initialize_container_runtime_state() {
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    PROJECT_ROOT_WRITABLE=true
    GITCONFIG_MOUNT=()
    ROOTFS_FLAG=()
}

invalidate_project_mount_inventory() {
    PROJECT_MOUNT_INVENTORY_READY=false
    EFFECTIVE_READONLY_PATHS=()
    EFFECTIVE_WRITABLE_PATHS=()
    PROJECT_MOUNTS=()
    HIDDEN_MASK_OPTIONS=()
}

validate_configured_readonly_paths() {
    local path root=''
    if [[ -n "${READONLY_PATHS[*]-}" ]]; then
        root=$(realpath -- "$PROJECT_DIR" 2>/dev/null) || root=''
    fi
    for path in "${READONLY_PATHS[@]}"; do
        check_configured_project_path "$path" READONLY_PATHS "$root" >/dev/null || return 1
    done
}

# Validate the complete input before resolving overlaps. Configuration remains
# unchanged for digest identity. Only a complete result is published; callers
# must stop on failure rather than consume partial or stale policy.
finalize_project_path_policy() {
    local setup_mode=${1:-initialize} key path relative classified records resolved kind root=true resolved_root='' published_root='' project_root=''
    local -a readonly=() writable=() hidden=() anchors=() publication=()
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    [[ -z "${WRITABLE_PATHS[*]-}" ]] || root=false
    records="root"$'\t'"$root"
    validate_disjoint_paths_lexical HIDDEN_PATHS "${HIDDEN_PATHS[@]}" || return 1
    validate_path_policy_mapping
    for key in "${CONFIG_ARRAY_KEYS[@]}"; do
        kind=${PROJECT_PATH_POLICY_KINDS[$key]}
        [[ "$kind" != ignore ]] || continue
        # shellcheck disable=SC2178 # Nameref to a declared array.
        local -n paths="$key"
        for path in "${paths[@]}"; do
            if [[ "$key" = READONLY_PATHS && ${2:-} = readonly-validated ]]; then
                relative=$path
            else
                if [[ -z "$project_root" ]]; then
                    project_root=$(realpath -- "$PROJECT_DIR" 2>/dev/null) || project_root=''
                fi
                relative=$(check_configured_project_path "$path" "$key" "$project_root") || return 1
            fi
            records+=$'\n'"$kind"$'\t'"$relative"
        done
    done
    for key in HOME_SETUP_SCRIPT SETUP_INPUT_SCRIPT; do
        path=${!key}
        [[ -n "$path" ]] || continue
        relative=$(resolve_setup_script_path "$path" "$key" "$setup_mode" "${HIDDEN_PATHS[@]}") || return 1
        anchors+=("$relative")
    done
    if [[ -n "${HOST_COMMAND_POLICY:-}" ]]; then
        relative=$(resolve_forwarding_policy_path "${HIDDEN_PATHS[@]}") || return 1
        anchors+=("$relative")
    fi
    if [[ -n "$SELECTED_DEV_CONTAINERFILE_INPUT" ]]; then
        classified=$(classify_trusted_file "$SELECTED_DEV_CONTAINERFILE_INPUT" "launch input") || return 1
        relative=${classified#*$'\t'}
        [[ -z "$relative" ]] || anchors+=("$relative")
    fi
    for path in "${anchors[@]}"; do records+=$'\nautomatic-anchor\t'"$path"; done
    resolved=$(core_tool path-policy "$GIT_RELAY_ACTIVE" "${LAUNCH_MODE:-normal}" <<< "$records") || return 1
    while IFS=$'\t' read -r kind path; do
        [[ -n "$path" ]] || die 'invalid resolved path policy record'
        case "$kind" in
            root) [[ -z "$published_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy root'
                published_root=$path; publication+=("$kind"$'\t'"$path") ;;
            ro|rw|review|anchor|hidden) publication+=("$kind"$'\t'"$path") ;;
            mount-root) [[ -z "$resolved_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy mount root'; resolved_root=$path ;;
            mount-ro) readonly+=("$path") ;;
            mount-rw) writable+=("$path") ;;
            mount-hidden) hidden+=("$path") ;;
            *) die 'invalid resolved path policy record' ;;
        esac
    done <<< "$resolved"
    [[ -n "$published_root" && -n "$resolved_root" ]] || die 'incomplete resolved path policy'
    RELAY_POLICY_RECORDS=$(printf '%s\n' "${publication[@]}") || return 1
    PROJECT_ROOT_WRITABLE=$resolved_root
    EFFECTIVE_HIDDEN_PATHS=("${hidden[@]}")
    PROJECT_POLICY_DECLARATIONS=$records
    PROJECT_PATH_POLICY_READY=true
    # Without the relay, declarations were validated against the actual
    # working tree. The relay still needs its separate clone inventory.
    if [[ "$GIT_RELAY_ACTIVE" = false ]]; then
        EFFECTIVE_READONLY_PATHS=("${readonly[@]}")
        EFFECTIVE_WRITABLE_PATHS=("${writable[@]}")
        PROJECT_MOUNT_INVENTORY_READY=true
    fi
}

assert_project_path_policy_ready() {
    if [[ ${PROJECT_PATH_POLICY_READY:-false} != true ]]; then
        printf 'Error: internal error: project path policy has not been finalized\n' >&2
        return 1
    fi
}

assert_project_mount_inventory_ready() {
    assert_project_path_policy_ready || return 1
    if [[ "$PROJECT_MOUNT_INVENTORY_READY" != true ]]; then
        printf 'Error: internal error: project mount inventory has not been established\n' >&2
        return 1
    fi
}

# Only save/restore/resume establish actual clone mounts. Preparation may
# create directories, but cannot publish an attachment or launch inventory.
resolve_clone_mounts() {
    assert_project_path_policy_ready || return 1
    invalidate_project_mount_inventory
    local result kind path root='' malformed=false
    local -a readonly=() writable=()
    case "$1" in
        save|restore|resume) ;;
        *) return 1 ;;
    esac
    result=$(clone_mount_records "$1") || return 1
    while IFS=$'\t' read -r kind path; do
        [[ -n "$path" ]] || { malformed=true; break; }
        case "$kind" in
            root) [[ -z "$root" && "$path" = "$PROJECT_ROOT_WRITABLE" ]] || { malformed=true; break; }; root=$path ;;
            ro) readonly+=("$path") ;;
            rw) writable+=("$path") ;;
            *) malformed=true; break ;;
        esac
    done <<< "$result"
    if [[ "$malformed" = true || -z "$root" ]]; then
        printf 'Error: invalid clone mount inventory returned by jailbox-core\n' >&2
        return 1
    fi
    EFFECTIVE_READONLY_PATHS=("${readonly[@]}")
    EFFECTIVE_WRITABLE_PATHS=("${writable[@]}")
    PROJECT_MOUNT_INVENTORY_READY=true
}

build_hidden_mask_option() {
    local path mask=''
    for path in "${EFFECTIVE_HIDDEN_PATHS[@]}"; do
        mask+=${mask:+:}$REMOTE_PATH/$path
    done
    [[ -z "$mask" ]] || printf 'mask=%s' "$mask"
}

build_project_mounts() {
    local path mask sorted mode source
    local -a mounts=() masks=() paths=()
    # Recheck original trusted-input spellings immediately before assembling
    # arguments, so replacement with a symlink still fails.
    finalize_project_path_policy "${1:-initialize}" || return 1
    if [[ "$GIT_RELAY_ACTIVE" = true ]]; then
        resolve_clone_mounts save || return 1
    fi
    assert_project_mount_inventory_ready || return 1
    mask=$(build_hidden_mask_option) || return 1
    [[ -z "$mask" ]] || masks=(--security-opt "$mask")
    paths=("${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}")
    if [[ -n "${paths[*]-}" ]]; then
        source=$(project_root_mount_source) || return 1
        # Bytewise sorting puts a prefix before its descendants, regardless of
        # category. Nested overlays implement most-specific policy; retain RO
        # entries below writable exceptions even with another RO ancestor.
        sorted=$(printf '%s\n' "${paths[@]}" | LC_ALL=C sort) || return 1
        while IFS= read -r path; do
            mode=rw
            if project_path_in_list "$path" "${EFFECTIVE_READONLY_PATHS[@]}"; then mode=ro; fi
            mounts+=(-v "$source/$path:$REMOTE_PATH/$path:Z,$mode,rprivate")
        done <<< "$sorted"
    fi
    PROJECT_MOUNTS=("${mounts[@]}")
    HIDDEN_MASK_OPTIONS=("${masks[@]}")
}

assert_container_launch_state() {
    assert_project_mount_inventory_ready || return 1
    if [[ -n "${EFFECTIVE_READONLY_PATHS[*]-}${EFFECTIVE_WRITABLE_PATHS[*]-}" && -z "${PROJECT_MOUNTS[*]-}" ]]; then
        die 'internal error: container launch requires assembled project mount arguments'
    fi
    local mask
    mask=$(build_hidden_mask_option) || return 1
    if [[ -n "$mask" ]]; then
        [[ ${#HIDDEN_MASK_OPTIONS[@]} = 2 && ${HIDDEN_MASK_OPTIONS[0]} = --security-opt &&
           ${HIDDEN_MASK_OPTIONS[1]} = "$mask" ]] || die 'internal error: container launch requires initialized hidden masks'
    else
        [[ -z "${HIDDEN_MASK_OPTIONS[*]-}" ]] || die 'internal error: unexpected hidden masks'
    fi
    assert_config_digest_ready
    [ -n "$JAILBOX_IMAGE" ] || die "internal error: container launch requires initialized image state"
    [ -n "${NETWORK_STATE[selected_network]}" ] || die "internal error: container launch requires initialized network state"
    [ "${ROOTFS_FLAG[*]-}" = "--read-only" ] || \
        die "internal error: container launch requires read-only rootfs state"
    [[ -n "$SSHD_RUNTIME_DIR" && -d "$SSHD_RUNTIME_DIR" ]] || \
        die "internal error: container launch requires initialized SSH runtime state"
    [[ -n "$KEY_FILE" && -f "$SSHD_RUNTIME_DIR/authorized_keys" ]] || \
        die "internal error: container launch requires initialized SSH credentials"
    [[ "$LOCAL_PORT" =~ ^[0-9]+$ &&
        "$LOCAL_PORT" -ge 1 && "$LOCAL_PORT" -le 65535 ]] || \
        die "internal error: container launch requires a valid SSH port"
    [[ -n "$CONTAINER_NAME" && -n "$VOLUME_NAME" ]] || \
        die "internal error: container launch requires initialized resource names"
    [[ -n "$PROJECT_DIR" && -n "$REMOTE_PATH" ]] || \
        die "internal error: container launch requires initialized project paths"
}

start_jailbox_container() {
    assert_container_launch_state || return 1

    [[ "${MANAGED_ID:-}" =~ ^[1-9][0-9]{0,4}$ ]] || die 'managed image identity is not initialized'
    local project_options=Z,rprivate project_source
    project_source=$(project_root_mount_source) || return 1
    [[ "$PROJECT_ROOT_WRITABLE" = true ]] || project_options=Z,ro,rprivate
    echo "🚢 Starting jailbox..."
    # Authentication files are prepared on the host and mounted read-only.
    # /run stays private to the managed UID and contains only mutable daemon
    # state alongside the immutable authentication mount. For tmpfs, U=true
    # asks Podman to set mount ownership to the container user.
    # /tmp is deliberately exec-capable: the home volume and project mount are
    # writable+exec, so noexec on /tmp adds no containment — it only breaks
    # tools that extract native code to the temp dir at runtime (Bun
    # single-file binaries, PyInstaller, .NET single-file, AppImage).
    podman run -d \
        --name "$CONTAINER_NAME" \
        --cidfile "$SSH_GENERATION_DIR/container-id" \
        --label "jailbox.launch-mode=$LAUNCH_MODE" \
        --http-proxy=false \
        --env "JAILBOX_SSH_PROXY_URL=${NETWORK_STATE[proxy_url]}" \
        "${CONFIG_DIGEST_LABEL_ARGS[@]}" \
        --userns="keep-id:uid=$MANAGED_ID,gid=$MANAGED_ID" \
        --user "$MANAGED_ID:$MANAGED_ID" \
        --network "${NETWORK_STATE[selected_network]}" \
        "${ROOTFS_FLAG[@]}" \
        --tmpfs /tmp:rw,size=512m \
        --mount type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true \
        -v "$SSHD_RUNTIME_DIR:/run/jailbox-sshd:ro,Z" \
        -v "$VOLUME_NAME:/home/$MANAGED_USER" \
        "${GITCONFIG_MOUNT[@]}" \
        -p 127.0.0.1:"$LOCAL_PORT":2222 \
        -v "$project_source:$REMOTE_PATH:$project_options" \
        "${PROJECT_MOUNTS[@]}" \
        "${HIDDEN_MASK_OPTIONS[@]}" \
        --memory="$MEMORY_LIMIT" \
        --cpus="$CPU_LIMIT" \
        --pids-limit="$PIDS_LIMIT" \
        --cap-drop=ALL \
        --security-opt=no-new-privileges \
        "$JAILBOX_IMAGE"
}

resume_jailbox_container() {
    podman start "$CONTAINER_NAME" || fail_sandbox_readiness "could not start development container '$CONTAINER_NAME'"
}

inspect_launch_mode() {
    case "${RESOURCE_DETAIL[container:$CONTAINER_NAME]-}" in
        normal|maintenance) printf '%s\n' "${RESOURCE_DETAIL[container:$CONTAINER_NAME]}" ;;
        *) die 'invalid recorded sandbox mode' ;;
    esac
}

inspect_container_lifecycle_state() {
    local state
    if ! observed_resource_present "container:$1"; then printf 'absent\n'; return 0; fi
    state=${RESOURCE_STATE[container:$1]-unreadable}
    case "$state" in
        running|exited|stopped|created|configured) printf '%s\n' "$state" ;;
        unreadable) die "could not inspect state of '$1'" ;;
        *) refuse_sandbox "container '$1' has unsupported state '$state'" ;;
    esac
}

validate_development_mounts() {
    assert_project_mount_inventory_ready || return 1
    local mask source
    source=$(project_root_mount_source) || return 1
    mask=$(build_hidden_mask_option) || return 1
    compatibility_result container-policy "$CONTAINER_NAME" "${1:-}" '' '' development \
        "$source" "$REMOTE_PATH" "/home/$MANAGED_USER" "$VOLUME_NAME" "$PROJECT_ROOT_WRITABLE" \
        "$SSH_GENERATION_DIR" "$SSHD_RUNTIME_DIR" "${NETWORK_STATE[proxy_url]}" "$LOCAL_PORT" "$mask" \
        "${#EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}"
}

validate_running_development() {
    validate_development_session full
}

check_readonly_mounts() {
    validate_development_session mounts
}

# Inventory observation deliberately does not inspect configuration, health,
# SSH, or compatibility. A present container is running or stopped; failed or
# malformed inspection is an observation error, never a known stopped state.
inspect_container_running() {
    local running
    running=$(podman container inspect "$1" \
        --format '{{.State.Running}}' 2>/dev/null && printf '.') || {
        printf 'Error: could not inspect development container state\n' >&2
        return 1
    }
    case "$running" in
        $'true\n.') printf 'running\n' ;;
        $'false\n.') printf 'stopped\n' ;;
        *) printf 'Error: invalid development container state inspection\n' >&2; return 1 ;;
    esac
}
