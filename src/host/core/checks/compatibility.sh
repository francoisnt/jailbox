environment_config_names() {
    compgen -A export JAILBOX_CONFIG_ || true
}

# Compatibility coordination owns the current inspection snapshot, shared by
# launch and attachment. It is not a live inventory or a cross-command cache;
# callers use it only after successful inspection and before dependent mutation.
OBSERVED_RESOURCES=()
OBSERVED_DEV_STATE=absent
OBSERVED_PROXY_STATE=absent

RESOURCE_SNAPSHOT=''
RESOURCE_PROXY_GATEWAY=''
# Setup failure recovery can refresh the snapshot in the EXIT trap.
declare -gA RESOURCE_STATUS=() RESOURCE_DETAIL=() RESOURCE_STATE=()

initialize_compatibility_observation() {
    OBSERVED_RESOURCES=()
    OBSERVED_DEV_STATE=absent
    OBSERVED_PROXY_STATE=absent
    RESOURCE_SNAPSHOT=''
    RESOURCE_PROXY_GATEWAY=''
    RESOURCE_STATUS=() RESOURCE_DETAIL=() RESOURCE_STATE=()
}

refresh_compatibility_observation() {
    local response record target status value extra
    local -a volumes=() observation=()
    RESOURCE_SNAPSHOT=''
    RESOURCE_STATUS=() RESOURCE_DETAIL=() RESOURCE_STATE=()
    RESOURCE_PROXY_GATEWAY=''
    [[ ${1:-} = structure ]] || volumes=("$VOLUME_NAME")
    response=$(core_tool observe-project "$CONTAINER_NAME" "$PROXY_NAME" "$NETWORK_NAME" "${volumes[@]}") || return 1
    # The first line is the JSON snapshot. Split lines without globbing it.
    mapfile -t observation <<< "$response" || return 1
    [[ ${#observation[@]} -gt 1 && -n "${observation[0]}" ]] || die 'invalid project observation'
    for record in "${observation[@]:1}"; do
        IFS=$'\t' read -r target status value extra <<< "$record" || return 1
        [[ "$target" =~ ^(container|network|volume):[a-z0-9-]+$ ]] || die 'invalid project observation'
        if [[ "$status" = failed && "$target" != volume:* && ${1:-} != structure ]]; then
            die "could not determine whether ${target%%:*} '${target#*:}' exists with Podman; resolve the inspection failure before choosing recovery"
        fi
        RESOURCE_STATUS[$target]=$status
        case "$target" in
            container:*)
                RESOURCE_STATE[$target]=$value
                if [[ "$target" = "container:$PROXY_NAME" ]]; then RESOURCE_PROXY_GATEWAY=$extra; fi
                ;;
            network:*) RESOURCE_DETAIL[$target]=$value ;;
            volume:*) RESOURCE_DETAIL[$target]=$value; RESOURCE_STATE[$target]=$extra ;;
        esac
    done
    RESOURCE_SNAPSHOT=${observation[0]}
}

compatibility_result() {
    local result
    result=$(core_tool "$@" <<< "$RESOURCE_SNAPSHOT") || return 1
    case "$result" in
        ok) ;;
        'refuse '*) refuse_sandbox "${result#refuse }" ;;
        'ssh '*) ssh_state_error "${result#ssh }" "$SSH_STOP_GUIDANCE. $RELAUNCH_GUIDANCE" ;;
        *) die 'invalid project compatibility result' ;;
    esac
}

inspect_development_ssh_port() {
    local result
    result=$(core_tool ssh-publication "$CONTAINER_NAME" <<< "$RESOURCE_SNAPSHOT") || return 1
    case "$result" in
        'ok '*) printf '%s\n' "${result#ok }" ;;
        'refuse '*) refuse_sandbox "${result#refuse }" ;;
        *) die 'invalid SSH port publication result' ;;
    esac
}

# Query the current compatibility snapshot; return 0 for present, 1 for absent.
# No engine call, refresh, or launch-bookkeeping update occurs here.
observed_resource_present() {
    local target
    for target in "${OBSERVED_RESOURCES[@]}"; do
        [ "$target" != "$1" ] || return 0
    done
    return 1
}

RELAUNCH_GUIDANCE="Repeat your original launch with the intended settings, including any --config selection. Machine callers use 'jailcore up' only with the matching machine environment."
ATTACH_POLICY_GUIDANCE="First check that your settings match the launch policy. Use the same file and --config selection for jailbox exec and jailbox shell. Machine callers must supply an environment with the same protections and editor hosts."

sandbox_stop_guidance() {
    local policy=absent probe=0
    jailbox_resource_exists volume "$VOLUME_NAME" || probe=$?
    case "$probe" in
        0) policy=$(home_retention_policy) || return 1 ;;
        1) ;;
        *) printf 'Could not inspect home retention; resolve the engine error before choosing recovery.\n' >&2; return 1 ;;
    esac
    printf "Run 'jailbox stop' to remove containers, networks and SSH credentials. "
    case "$policy" in
        true) printf 'It deletes the recorded ephemeral home. ' ;;
        false) printf 'It preserves the persistent home. ' ;;
    esac
    printf '%s\n' "$RELAUNCH_GUIDANCE"
}

refuse_sandbox() {
    local guidance
    if [ "$LAUNCH_CONVERGING" = true ]; then
        fail_sandbox_readiness "$@"
    fi
    guidance=$(sandbox_stop_guidance) || die "could not inspect home retention; resolve the engine error before choosing recovery"
    die "refusing sandbox reuse: $*. $guidance"
}

# Uses the current phase's snapshot. Refreshes OBSERVED_* and derived
# network/image-selection/mount inputs. Does not reset or record launch attempts.
# Returns nonzero or exits with recovery guidance on failure; partial outputs
# must not authorize mutation. Launch and attach differ only in input selection.
inspect_sandbox_compatibility() {
    local mode="${1:-launch}" setup_mode=mounted
    local target
    local -a targets=()
    [[ -n "$RESOURCE_SNAPSHOT" ]] || die "internal error: project compatibility observation has not been refreshed"
    project_resource_targets targets || return 1
    OBSERVED_RESOURCES=()
    for target in "${targets[@]}"; do
        case "${RESOURCE_STATUS[$target]-}" in
            present) OBSERVED_RESOURCES+=("$target") ;;
            absent) ;;
            *) die "could not determine whether ${target%%:*} '${target#*:}' exists with Podman" ;;
        esac
    done
    OBSERVED_DEV_STATE=$(inspect_container_lifecycle_state "$CONTAINER_NAME") || return 1
    OBSERVED_PROXY_STATE=$(inspect_container_lifecycle_state "$PROXY_NAME") || return 1
    inspect_network_compatibility || return 1
    validate_ssh_state_path || return 1
    validate_runtime_files || return 1
    if [ "$OBSERVED_DEV_STATE" = absent ]; then
        require_ssh_generation_absent || { sandbox_stop_guidance >&2; return 1; }
    else
        LOCAL_PORT=$(inspect_development_ssh_port) || return 1
        validate_ssh_resume || { sandbox_stop_guidance >&2; return 1; }
    fi
    if [[ "$mode" = launch && "$OBSERVED_DEV_STATE" != running ]]; then
        setup_mode=bind
        if [[ "$OBSERVED_DEV_STATE" = absent ]] && ! observed_resource_present "volume:$VOLUME_NAME"; then
            setup_mode=initialize
        fi
    fi
    finalize_project_path_policy "$setup_mode" || return 1
    validate_sandbox_structure
}

# Checks observed container structure and relationships, without live service probes
# or repair. Required inspection failures and incompatibilities refuse reuse.
validate_sandbox_structure() {
    local name external='' ip=''
    for name in "$CONTAINER_NAME" "$PROXY_NAME"; do
        case "${RESOURCE_STATUS[container:$name]-}" in
            absent) continue ;;
            present) ;;
            *) die "could not determine whether container '$name' exists with Podman" ;;
        esac
        if [[ "$name" = "$PROXY_NAME" ]]; then
            external="${NETWORK_NAME}-external"
            ip=${NETWORK_STATE[proxy_url]#http://}
            ip=${ip%:8888}
        fi
        if [[ "$name" = "$CONTAINER_NAME" ]]; then
            validate_development_mounts "${NETWORK_STATE[selected_network]}" || return 1
        else
            compatibility_result container-policy "$name" "${NETWORK_STATE[selected_network]}" "$external" "$ip" structure || return 1
            validate_proxy_configuration || return 1
        fi
    done
}

# Policy is evaluated against this phase's snapshot, before any mutation.
require_compatible_project_resources() {
    local summary guidance policy
    assert_config_digest_ready || return 1
    summary=$(core_tool digest-policy "$CONFIG_DIGEST" "$CONTAINER_NAME" "$PROXY_NAME" "$NETWORK_NAME" <<< "$RESOURCE_SNAPSHOT") || return 1
    case "$summary" in
        ok) return 0 ;;
        'refuse '*) summary=${summary#refuse } ;;
        *) die 'invalid digest inspection result' ;;
    esac
    guidance=""
    if [[ ${1:-} = attach ]]; then
        guidance="$ATTACH_POLICY_GUIDANCE "
    fi
    guidance+="To recreate containers and networks, run 'jailbox stop'."
    if [[ ${RESOURCE_STATUS[volume:$VOLUME_NAME]-} = present ]]; then
        policy=${RESOURCE_DETAIL[volume:$VOLUME_NAME]}
        case "$policy" in
            true) guidance+=" Stop deletes the recorded ephemeral home." ;;
            *) guidance+=" Stop preserves the persistent home." ;;
        esac
    fi
    # Attempt the required refusal before advisory context. Output failures
    # must neither suppress this attempt nor change the refusal's exit status.
    # Keep the prefix consistent with die in host/core/common.sh; calling die here
    # would exit before the advisory context can be attempted.
    printf 'Error: %s\n' "refusing to reuse project resources that do not match this configuration and jailbox version: $summary. $guidance $RELAUNCH_GUIDANCE" >&2 || true
    if [[ ${1:-} = attach ]]; then
        print_attachment_digest_context >&2 || true
    fi
    exit 1
}

# Current-side context only: the digest cannot recover launch-side inputs.
# Iterate public declarations, then name-only metadata; never serialize values.
print_attachment_digest_context() {
    local key name prefix separator=""
    local -a names=() selected=()
    mapfile -t names < <(environment_config_names)
    for key in "${CONFIG_SCALAR_KEYS[@]}" "${CONFIG_ARRAY_KEYS[@]}"; do
        prefix="JAILBOX_CONFIG_$key"
        for name in "${names[@]}"; do
            if [[ "$name" = "$prefix" ]]; then
                selected+=("$name")
            elif is_config_array_key "$key" && [[ "$name" =~ ^${prefix}_(0|[1-9][0-9]*)$ ]]; then
                selected+=("$name")
            fi
        done
    done
    if [[ -n ${selected[*]-} ]]; then
        printf 'Current invocation configuration names: '
        for name in "${selected[@]}"; do
            printf '%s%s' "$separator" "$name"
            separator=', '
        done
        printf '\n'
    else
        printf 'Current invocation has no recognized JAILBOX_CONFIG_* environment variables.\n'
    fi
    printf 'This is current-side context only; it cannot identify which launch-side key differed. Attachment requires the same effective policy, not the same provenance.\n'
}

refuse_local_validation() {
    if [ "$LAUNCH_CONVERGING" = true ]; then fail_sandbox_readiness "$@"; fi
    die "$*"
}

refuse_downloader_sync() {
    if [ "$LAUNCH_CONVERGING" = true ]; then fail_sandbox_readiness "$@"; fi
    die "$*. $RELAUNCH_GUIDANCE"
}
