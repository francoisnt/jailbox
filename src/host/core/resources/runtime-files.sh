ensure_runtime_directory() {
    if [[ ! -d "$SSH_DIR" ]]; then record_launch_host_path_attempt "$SSH_DIR"; fi
    core_tool resource state-create "$SSH_DIR"
}

configure_runtime_mounts() {
    ensure_runtime_directory || return 1
    record_launch_host_path_attempt "$SSH_GENERATION_DIR"
}

validate_runtime_files() { core_tool resource state-check "$SSH_DIR"; }

publish_runtime_path_policy() {
    local relay_mode=off source
    assert_project_path_policy_ready || return 1
    assert_config_digest_ready
    [[ "$GIT_RELAY_ACTIVE" != true ]] || relay_mode=$GIT_RELAY
    source=$(project_root_mount_source) || return 1
    core_tool path-policy-file "$SSH_GENERATION_DIR/path-policy" "$relay_mode" "$CONFIG_DIGEST" \
        "$RELAY_LAUNCH_COMMIT" "$PROJECT_DIR" "$source" <<< "$PROJECT_POLICY_DECLARATIONS"
}
