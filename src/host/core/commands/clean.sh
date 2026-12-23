# commands — clean

clean_jailbox() {
    local name
    local -a present=() images=()

    while IFS= read -r name; do
        images+=("image:$name")
    done < <(project_cleanup_images)

    # Every target is probed before anything is removed.
    resolve_project_resources present "${images[@]}" || return 1
    printf 'Warning: %s It also removes the three derived image names.\n' "$CLEAN_WARNING" >&2
    retire_forwarding || return 1
    remove_git_relay_review || return 1
    echo "🧹 Cleaning up..."
    remove_project_resources "${present[@]}" || return 1
    rm -rf -- "$SSH_DIR"
    echo "✅ Done"
}

run_clean() {
    initialize_project_names
    require_command podman
    initialize_launch_state
    clean_jailbox
}
