# commands — validate

run_validate() {
    require_host_realpath || return 1
    require_host_sort || return 1
    load_environment_config || return 1
    validate_project_boundary || return 1
    detect_git_relay || return 1
    validate_configured_readonly_paths || return 1
    validate_hidden_git_paths || return 1
    validate_git_relay_remotes || return 1
    validate_local_build_inputs || return 1
    capture_forwarding_policy || return 1
    finalize_project_path_policy initialize readonly-validated || return 1
    describe_forwarding_policy || return 1
    printf 'Configuration and local launch inputs are valid; sandbox health and build success were not checked.\n'
}
