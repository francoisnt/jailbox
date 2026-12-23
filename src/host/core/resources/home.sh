home_retention_policy() {
    core_tool inventory retention "${1:-$VOLUME_NAME}"
}

CLEAN_WARNING="Save your work first. 'jailbox --clean' permanently deletes this project's home and runtime state and the sandbox Git clone, including uncommitted work and unpublished commits."

RESET_WARNING="Reset permanently deletes all home contents but preserves the sandbox Git clone."
RESET_GUIDANCE="Save needed home files first, then run 'jailbox reset'. $RESET_WARNING"

home_setup_recovery() {
    if [[ "$1" = true ]]; then
        printf "Fix any setup problem and run 'jailbox stop' to delete the recorded ephemeral home. %s" "$RELAUNCH_GUIDANCE"
    else
        printf 'The persistent home is retained. Fix any setup problem. %s %s' "$RESET_GUIDANCE" "$RELAUNCH_GUIDANCE"
    fi
}

# Read-only launch/attachment policy check. Exits with recovery guidance for
# incompatible or corrupt retention; stop uses the recorded policy separately.
require_compatible_home() {
    local policy generation result check=""
    if [[ ${1:-} = attach ]]; then check="$ATTACH_POLICY_GUIDANCE "; fi
    case "${RESOURCE_STATUS[volume:$VOLUME_NAME]-}" in
        absent) return 0 ;;
        present) ;;
        *) die "could not inspect retention metadata for home '$VOLUME_NAME'; resolve the inspection failure before choosing recovery" ;;
    esac
    policy=${RESOURCE_DETAIL[volume:$VOLUME_NAME]}
    generation=${RESOURCE_STATE[volume:$VOLUME_NAME]}
    result=$(core_tool resource home-check "$SSH_DIR" "$policy" "$generation" "${RESOURCE_STATUS[container:$CONTAINER_NAME]-}" "$EPHEMERAL_HOME") || return 1
    case "$result" in
        ok) return 0 ;;
        pending) die "home '$VOLUME_NAME' has pending or unverified setup; refusing launch and attachment. $(home_setup_recovery "$policy")" ;;
        corrupt) die "home '$VOLUME_NAME' has corrupt retention metadata; refusing reuse. Fix any setup problem. $RESET_GUIDANCE $RELAUNCH_GUIDANCE" ;;
        persistent) die "home '$VOLUME_NAME' is persistent; refusing a change to ephemeral. ${check}Set EPHEMERAL_HOME=false (JAILBOX_CONFIG_EPHEMERAL_HOME=false for machine callers) to retain it and skip new-home setup. Want a fresh home instead? $RESET_GUIDANCE Then keep ephemeral mode enabled for the new home. $RELAUNCH_GUIDANCE" ;;
        ephemeral) die "home '$VOLUME_NAME' is ephemeral. ${check}Keep EPHEMERAL_HOME=true to retain it or run 'jailbox stop' (deletes the recorded ephemeral home) to change to persistent. $RELAUNCH_GUIDANCE" ;;
        orphaned) die "home '$VOLUME_NAME' is an orphaned ephemeral home; run 'jailbox stop' (deletes the recorded ephemeral home). $RELAUNCH_GUIDANCE" ;;
        unknown-container) die "could not determine whether container '$CONTAINER_NAME' exists with Podman" ;;
        *) die 'invalid home inspection result' ;;
    esac
}

create_home_volume() {
    # In Podman's rootless parent namespace, 0:0 is the invoking host
    # user/group. The runtime maps those owners to its selected managed ID.
    core_tool inventory create-home "$VOLUME_NAME" "$EPHEMERAL_HOME" "$1"
}

remove_home_setup_record() {
    core_tool resource home-remove "$SSH_DIR"
}
