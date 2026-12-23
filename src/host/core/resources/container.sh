# Container observation, structure, mounts, and explicit start operations.

EFFECTIVE_READONLY_PATHS=()
EFFECTIVE_WRITABLE_PATHS=()
EFFECTIVE_HIDDEN_PATHS=()
PROJECT_ROOT_WRITABLE=true
RELAY_POLICY_RECORDS=''
PROJECT_POLICY_DECLARATIONS=''
PROJECT_PATH_POLICY_READY=false
PROJECT_MOUNTS=()
HIDDEN_MASK_OPTIONS=()

initialize_container_runtime_state() {
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    PROJECT_ROOT_WRITABLE=true
}

invalidate_project_mount_inventory() {
    EFFECTIVE_OVERLAYS=()
    EFFECTIVE_READONLY_PATHS=()
    EFFECTIVE_WRITABLE_PATHS=()
    PROJECT_MOUNTS=()
    HIDDEN_MASK_OPTIONS=()
}

validate_configured_readonly_paths() {
    [[ -z "${READONLY_PATHS[*]-}" ]] || project_config config-readonly "$GIT_RELAY_ACTIVE"
}

# Publish only a complete policy. Revalidate the original spellings whenever
# the mount builder runs, including after image preparation.
finalize_project_path_policy() {
    local result records resolved kind path resolved_root='' published_root=''
    local -a readonly=() writable=() hidden=() publication=() overlays=()
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    result=$(project_config config-policy "$GIT_RELAY_ACTIVE" "${1:-initialize}" "$SELECTED_DEV_CONTAINERFILE_INPUT") || return 1
    records=${result%%$'\nresolved\n'*}
    resolved=${result#*$'\nresolved\n'}
    [[ "$records" = root$'\t'* && "$resolved" != "$result" ]] || die 'incomplete resolved path policy'
    while IFS=$'\t' read -r kind path; do
        [[ -n "$path" ]] || die 'invalid resolved path policy record'
        case "$kind" in
            root) [[ -z "$published_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy root'
                published_root=$path; publication+=("$kind"$'\t'"$path") ;;
            ro|rw|review|anchor|hidden) publication+=("$kind"$'\t'"$path") ;;
            mount-root) [[ -z "$resolved_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy mount root'; resolved_root=$path ;;
            mount-ro) readonly+=("$path"); overlays+=("ro"$'\t'"$path") ;;
            mount-rw) writable+=("$path"); overlays+=("rw"$'\t'"$path") ;;
            mount-hidden) hidden+=("$path") ;;
            *) die 'invalid resolved path policy record' ;;
        esac
    done <<< "$resolved"
    [[ -n "$published_root" && -n "$resolved_root" ]] || die 'incomplete resolved path policy'
    RELAY_POLICY_RECORDS=$(printf '%s\n' "${publication[@]}") || return 1
    PROJECT_ROOT_WRITABLE=$resolved_root
    EFFECTIVE_HIDDEN_PATHS=("${hidden[@]}")
    PROJECT_POLICY_DECLARATIONS=$records
    EFFECTIVE_READONLY_PATHS=("${readonly[@]}")
    EFFECTIVE_WRITABLE_PATHS=("${writable[@]}")
    EFFECTIVE_OVERLAYS=("${overlays[@]}")
    PROJECT_PATH_POLICY_READY=true

}

assert_project_path_policy_ready() {
    if [[ ${PROJECT_PATH_POLICY_READY:-false} != true ]]; then
        printf 'Error: internal error: project path policy has not been finalized\n' >&2
        return 1
    fi
}

# Expose the resolved mount options to passive runtime probes as well.
build_project_mounts() {
    local source result mask
    local -a options
    finalize_project_path_policy "${1:-initialize}" || return 1
    source=$(project_root_mount_source) || return 1
    result=$(core_tool resource mounts "$source" "$REMOTE_PATH" "${#EFFECTIVE_OVERLAYS[@]}" \
        "${EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}") || return 1
    mapfile -t options <<< "$result"
    [[ "${options[0]}" = mask$'\t'* ]] || die 'incomplete mount arguments'
    mask=${options[0]#*$'\t'}
    [[ -z "$mask" ]] || HIDDEN_MASK_OPTIONS=(--security-opt "$mask")
    PROJECT_MOUNTS=("${options[@]:1}")
}

start_jailbox_container() {
    assert_project_path_policy_ready || return 1
    assert_config_digest_ready || return 1
    local source
    source=$(project_root_mount_source) || return 1
    echo "🚢 Starting jailbox..."
    core_tool resource run "$CONTAINER_NAME" "$SSH_GENERATION_DIR" "${CONFIG_DIGEST_LABEL_ARGS[1]}" \
        "$MANAGED_ID" "${NETWORK_STATE[selected_network]}" "${NETWORK_STATE[proxy_url]}" \
        "$VOLUME_NAME" "$MANAGED_USER" "$LOCAL_PORT" "$MEMORY_LIMIT" "$CPU_LIMIT" "$PIDS_LIMIT" \
        "$PROJECT_ROOT_WRITABLE" "$JAILBOX_IMAGE" "$source" "$REMOTE_PATH" \
        "${#EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}"
}

resume_jailbox_container() {
    core_tool resource start-development "$CONTAINER_NAME" || fail_sandbox_readiness "could not start development container '$CONTAINER_NAME'"
}

inspect_container_lifecycle_state() {
    local state
    if ! observed_resource_present "container:$1"; then printf 'absent\n'; return 0; fi
    state=${RESOURCE_STATE[container:$1]-unreadable}
    case "$state" in
        usable:*) printf '%s\n' "${state#usable:}" ;;
        unsupported:*) refuse_sandbox "container '$1' has unsupported state '${state#unsupported:}'" ;;
        *) die "could not inspect state of '$1'" ;;
    esac
}

validate_development_mounts() {
    assert_project_path_policy_ready || return 1
    local mask source
    source=$(project_root_mount_source) || return 1
    mask=''
    if [[ -n "${EFFECTIVE_HIDDEN_PATHS[*]-}" ]]; then
        mask=$(core_tool resource mounts "$source" "$REMOTE_PATH" 0 "${EFFECTIVE_HIDDEN_PATHS[@]}") || return 1
        mask=${mask#*$'\t'}
    fi
    compatibility_result container-policy "$CONTAINER_NAME" "${1:-}" '' '' development \
        "$source" "$REMOTE_PATH" "/home/$MANAGED_USER" "$VOLUME_NAME" "$PROJECT_ROOT_WRITABLE" \
        "$SSH_GENERATION_DIR" "$SSHD_RUNTIME_DIR" "${NETWORK_STATE[proxy_url]}" "$mask" \
        "${#EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}"
}

validate_running_development() {
    validate_development_session full
}

check_readonly_mounts() {
    validate_development_session mounts
}
