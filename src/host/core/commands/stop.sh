# commands — stop and reset

stop_jailbox() {
    local target policy action=${1:-stop} keep_home=false
    local -a present=() removable=()

    resolve_project_resources present || return 1

    if [[ " ${present[*]} " == *" volume:$VOLUME_NAME "* ]]; then
        policy=$(home_retention_policy "$VOLUME_NAME") || return $?
        if [[ "$action" != reset && "$policy" != true ]]; then
            keep_home=true
            [[ "$policy" != corrupt ]] || \
                printf "Warning: home '%s' has corrupt retention metadata; preserving it.\n" "$VOLUME_NAME" >&2
        fi
    fi

    if [[ "$action" = reset ]]; then
        printf 'Warning: %s\n' "$RESET_WARNING" >&2 || return 1
    fi
    retire_forwarding || return 1

    for target in "${present[@]}"; do
        if [[ "$target" = "volume:$VOLUME_NAME" && "$keep_home" = true ]]; then
            continue
        fi
        removable+=("$target")
    done
    if [ -n "${removable[*]-}" ]; then
        echo "🛑 Stopping jailbox..."
        remove_project_resources "${removable[@]}" || return 1
    fi
    # A prior stop can have removed the volume before reaching its receipt.
    if [[ "$keep_home" = false ]]; then
        remove_home_setup_record || return 1
    fi
    if [ -z "${removable[*]-}" ]; then
        # Orphaned credentials are removable state even when no Podman object is,
        # so report the cleanup instead of claiming there was nothing to do.
        assert_ssh_state_initialized
        if ssh_generation_present; then
            remove_ssh_generation || return 1
            echo "🧹 Removed orphaned SSH credentials."
        else
            echo "No jailbox resources to $action."
        fi
        return 0
    fi
    remove_ssh_generation || return 1
    if [[ "$action" = reset ]]; then
        echo "✅ Reset complete"
    else
        echo "✅ Stopped"
    fi
}

run_stop() {
    initialize_project_names || return 1
    require_command podman || return 1
    initialize_ssh_state || return 1
    stop_jailbox "${1:-stop}"
}

run_reset() {
    run_stop reset
}
