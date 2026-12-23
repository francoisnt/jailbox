# commands — host review

run_review_prepare() {
    if [[ $# -gt 1 ]]; then
        printf 'Usage: jailcore review-prepare [BRANCH]\n' >&2
        return 2
    fi
    exec_review_tool git-review-prepare "$@"
}

run_review_apply() {
    if [[ $# != 3 ]]; then
        printf 'Usage: jailcore review-apply BRANCH CANDIDATE TOKEN\n' >&2
        return 2
    fi
    exec_review_tool git-review-apply "$@"
}

# Replace the public CLI process so review's signal handler owns cancellation.
exec_review_tool() {
    local operation=$1 version program="$SCRIPT_DIR/libexec/jailbox-core"
    shift
    require_private_program "$program" || return 1
    read_jailbox_version version || return 1
    initialize_project_names || return 1
    exec "$program" "$version" "$operation" "$PROJECT_STATE_ROOT/projects/$PROJECT_HASH/git-relay" "$PROJECT_DIR" "$@"
}
