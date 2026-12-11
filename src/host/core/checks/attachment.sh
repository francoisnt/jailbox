# checks — attachment

validate_existing_sandbox_health() {
    if [ "$OBSERVED_DEV_STATE" = running ]; then
        validate_development_session full "${FORWARD_PENDING_PROOF[@]}" || return 1
    fi
    if [ "$OBSERVED_PROXY_STATE" = running ]; then
        validate_proxy_ready || return 1
    fi
    if [ "$OBSERVED_DEV_STATE" = running ] && [ "$OBSERVED_PROXY_STATE" = running ]; then
        validate_egress_session || return 1
    fi
}

post_start_validation() {
    local result
    if [[ -n "${EGRESS_ALLOW[*]-}" ]]; then
        validate_egress_session launch || return 1
    else
        result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" downloader 1 check-disable) || return 1
        [[ "$result" = ok ]] || refuse_downloader_sync 'stale managed downloader settings remain'
    fi
}

# One read-only attachment boundary, shared by all transport consumers. Loads
# invocation state, checks compatibility, then verifies live readiness. No repair
# or creation occurs. Failure returns nonzero or exits with a diagnostic; callers
# must not publish connection records or start a user session unless it succeeds.
validate_attachment() {
    require_command podman || return 1
    require_command ssh || return 1
    require_command ssh-keygen || return 1
    require_host_realpath || return 1
    require_host_sort || return 1
    validate_project_boundary || return 1
    initialize_project_names || return 1
    initialize_config_digest_state || return 1
    initialize_dev_image_state || return 1
    initialize_ssh_state || return 1
    initialize_git_relay_state || return 1
    initialize_network_state || return 1
    initialize_container_runtime_state || return 1
    initialize_compatibility_observation || return 1
    initialize_convergence_state || return 1
    initialize_runtime_ids || return 1
    local mode
    refresh_compatibility_observation || return 1
    case "${RESOURCE_STATUS[container:$CONTAINER_NAME]-}" in
        present) mode=$(inspect_launch_mode) || return 1; select_launch_mode "$mode" || return 1 ;;
        absent) die "development sandbox is absent; run 'jailbox up' or 'jailbox up-maintain' before attaching" ;;
        *) die "could not inspect existing sandbox mode" ;;
    esac
    validate_ssh_state_path || return 1
    detect_git_relay || return 1
    [[ "$LAUNCH_MODE" != maintenance || "$GIT_RELAY_ACTIVE" = true ]] || die "maintenance mode requires the Git relay"
    validate_configured_readonly_paths || return 1
    require_compatible_home || return 1
    capture_forwarding_policy || return 1
    compute_config_digest attach || return 1
    require_compatible_project_resources attach || return 1
    inspect_sandbox_compatibility attach readonly-validated || return 1
    [ "$OBSERVED_DEV_STATE" = running ] || die "development sandbox is $OBSERVED_DEV_STATE; run '$(launch_command)' before attaching"
    if [ -n "${EGRESS_ALLOW[*]-}" ]; then
        [ "$OBSERVED_PROXY_STATE" = running ] || die "proxy is $OBSERVED_PROXY_STATE; run '$(launch_command)' before attaching"
    fi
    validate_forwarding_reuse defer-proof || return 1
    if [[ -n "${EGRESS_ALLOW[*]-}" ]]; then
        validate_development_session full "${FORWARD_PENDING_PROOF[@]}" || return 1
        validate_proxy_ready || return 1
        validate_egress_session attach || return 1
    else
        validate_development_session full "${FORWARD_PENDING_PROOF[@]}" downloader 1 check-disable || return 1
    fi
}
