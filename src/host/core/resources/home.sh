# resources — home

# Classify inside the template: arbitrary label bytes (including trailing
# newlines) must never become valid through shell command substitution. An
# absent key, a present empty value, and failed inspection stay distinct.
# Failed inspection exits. Recovery needs only this label and does not use
# the launch compatibility snapshot.
# shellcheck disable=SC2016 # Podman expands the Go template variables.
inspect_home_metadata() {
    local volume="${2:-$VOLUME_NAME}"
    local format='{{range $key, $value := .Labels}}{{if eq $key "jailbox.ephemeral-home"}}{{if eq $value "true"}}true{{else if eq $value "false"}}false{{else}}corrupt{{end}}{{end}}{{end}}'
    podman volume inspect "$volume" --format "$format" || \
        die "could not inspect retention metadata for home '$volume'; resolve the inspection failure before choosing recovery"
}

normalize_home_retention() {
    local policy=$1 volume="${2:-$VOLUME_NAME}"
    case "$policy" in
        "") printf 'false\n' ;;
        true|false|corrupt) printf '%s\n' "$policy" ;;
        *) die "unexpected home retention inspection result for '$volume'" ;;
    esac
}

home_retention_policy() {
    local policy volume="${1:-$VOLUME_NAME}"
    policy=$(inspect_home_metadata retention "$volume") || return $?
    normalize_home_retention "$policy" "$volume"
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

require_completed_home_setup() {
    local policy=$1 generation=$2 record
    # A required generation stays pending until its exact receipt exists.
    [[ "$generation" != plain ]] || return 0
    record="$SSH_DIR/home-setup-complete"
    validate_ssh_state_path || return 1
    if is_config_digest_value "$generation" &&
        validate_ssh_file "$SSH_DIR" 700 directory &&
        validate_ssh_file "$record" 600 file &&
        cmp -s "$record" <(printf '%s\n' "$generation"); then
        return 0
    fi
    die "home '$VOLUME_NAME' has pending or unverified setup; refusing launch and attachment. $(home_setup_recovery "$policy")"
}

# Read-only launch/attachment policy check. Exits with recovery guidance for
# incompatible or corrupt retention; stop uses the recorded policy separately.
require_compatible_home() {
    local policy generation check=""
    if [[ ${1:-} = attach ]]; then check="$ATTACH_POLICY_GUIDANCE "; fi
    case "${RESOURCE_STATUS[volume:$VOLUME_NAME]-}" in
        absent) return 0 ;;
        present) ;;
        *) die "could not inspect retention metadata for home '$VOLUME_NAME'; resolve the inspection failure before choosing recovery" ;;
    esac
    policy=${RESOURCE_DETAIL[volume:$VOLUME_NAME]}
    generation=${RESOURCE_STATE[volume:$VOLUME_NAME]}
    case "$policy" in
        true|false) require_completed_home_setup "$policy" "$generation" || return 1 ;;
        corrupt)
            die "home '$VOLUME_NAME' has corrupt retention metadata; refusing reuse. Fix any setup problem. $RESET_GUIDANCE $RELAUNCH_GUIDANCE"
            ;;
        *) die "could not inspect retention metadata for home '$VOLUME_NAME'; resolve the inspection failure before choosing recovery" ;;
    esac
    case "$policy" in
        false)
            if [[ "$EPHEMERAL_HOME" != false ]]; then
                local reason='refusing a change to ephemeral'
                if [[ "$EPHEMERAL_HOME_INFERRED" = true ]]; then
                    reason='setup defaults to an ephemeral home'
                fi
                die "home '$VOLUME_NAME' is persistent; $reason. ${check}Set EPHEMERAL_HOME=false (JAILBOX_CONFIG_EPHEMERAL_HOME=false for machine callers) to retain it and skip new-home setup. Want a fresh home instead? $RESET_GUIDANCE Then keep ephemeral mode enabled for the new home. $RELAUNCH_GUIDANCE"
            fi
            ;;
        true)
            case "${RESOURCE_STATUS[container:$CONTAINER_NAME]-}" in
                present) ;;
                absent) die "home '$VOLUME_NAME' is an orphaned ephemeral home; run 'jailbox stop' (deletes the recorded ephemeral home). $RELAUNCH_GUIDANCE" ;;
                *) die "could not determine whether container '$CONTAINER_NAME' exists with Podman" ;;
            esac
            [ "$EPHEMERAL_HOME" = true ] || \
                die "home '$VOLUME_NAME' is ephemeral. ${check}Keep EPHEMERAL_HOME=true to retain it or run 'jailbox stop' (deletes the recorded ephemeral home) to change to persistent. $RELAUNCH_GUIDANCE"
            ;;
    esac
}

create_home_volume() {
    # In Podman's rootless parent namespace, 0:0 is the invoking host
    # user/group. The runtime maps those owners to its selected managed ID.
    podman volume create --label "jailbox.ephemeral-home=$EPHEMERAL_HOME" \
        --label "jailbox.home-generation=$1" --opt o=uid=0,gid=0 "$VOLUME_NAME"
}

remove_home_setup_record() {
    local record="$SSH_DIR/home-setup-complete"
    if [[ -e "$record" || -L "$record" ]]; then
        validate_ssh_state_path || return 1
        rm -rf -- "$record" || return 1
    fi
}
