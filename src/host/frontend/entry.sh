# File-driven public workflows; all machine work runs in child processes.
# shellcheck source=src/host/frontend/file-policy.sh
source "$SCRIPT_DIR/host/frontend/file-policy.sh"
# shellcheck source=src/host/frontend/init.sh
source "$SCRIPT_DIR/host/frontend/init.sh"

run_launch() {
    # shellcheck source=src/host/frontend/editor.sh
    source "$SCRIPT_DIR/host/frontend/editor.sh"
    launch_file "$SCRIPT_DIR/jailbox" "$PROJECT_DIR" "$CONFIG_PATH_ARG" "${1:-editor}"
}

run_headless() {
    run_launch headless
}

run_init() {
    init_project_config "$PROJECT_DIR"
}

run_validate() {
    validate_file_config "$SCRIPT_DIR/jailbox" "$PROJECT_DIR" "$CONFIG_PATH_ARG"
}

run_review() {
    if [[ $# -gt 1 ]]; then
        printf 'Usage: jailbox review [BRANCH]\n' >&2
        return 2
    fi
    local program="$SCRIPT_DIR/libexec/jailbox-review"
    if [[ ! -x "$program" ]]; then
        printf 'Error: jailbox review helper is missing. Run scripts/build-programs.sh or reinstall jailbox.\n' >&2
        return 1
    fi
    exec "$program" review "$SCRIPT_DIR/jailbox" "$@"
}
