#!/bin/bash
# Test-only PATH wrapper. All ordinary calls reach the real executable. Only
# project-scoped persistent operations count as fault points; no production
# configuration or host module has an injection switch.
set -euo pipefail
name=${0##*/}
real="$LIFECYCLE_REAL_BIN/$name"
mutation=false
case "$name" in
    podman)
        # Fail only retention inspection; existence and unrelated inspections
        # still reach the engine so operational failure cannot masquerade as absence.
        if [[ ${1:-} = volume && ${2:-} = inspect && -n ${LIFECYCLE_FAIL_HOME_INSPECT:-} ]]; then
            if [[ " $* " != *' --format '* || "$*" = *jailbox.ephemeral-home* ]]; then
                for argument in "${@:3}"; do
                    [[ "$argument" != "$LIFECYCLE_FAIL_HOME_INSPECT" ]] || exit 125
                done
            fi
        fi
        if [[ ${1:-} = rm && ${LIFECYCLE_FAIL_REMOVE:-false} = true ]]; then exit 125; fi
        ;;
    git)
        # Pause after the native clone has populated its private staging
        # directory, before the core process can publish that directory.
        # Also pause after native review registration, before verification.
        if [[ ( " $* " = *' clone '* && " $* " = *' --no-local '* && " $* " = *" $XDG_STATE_HOME/"* ) ||
            ( ${1:-} = remote && ${2:-} = add && ${3:-} = jailbox && ${4:-} = jailbox::* ) ]]; then
            mutation=true
        fi
        ;;
    ssh)
        if [[ -n ${LIFECYCLE_SETUP_FRAME:-} && ${!#} = "/usr/local/lib/jailbox/jailbox-container dev exec /home/jailbox/project $LIFECYCLE_SETUP_FRAME" ]]; then
            mutation=true
        fi
        if [[ ${LIFECYCLE_FAIL_SSH:-false} = true ]]; then exit 255; fi
        ;;
esac
if [[ ${LIFECYCLE_READONLY:-false} = true ]]; then
    case "$name:$*" in
        podman:stop*|podman:rm*|podman:start*|podman:*\ create\ *|podman:*\ rm\ *|podman:build*|podman:pull*|podman:run*|podman:network\ connect*|podman:network\ disconnect*) mutation=true ;;
    esac
    if [[ "$mutation" = true ]]; then
        printf 'read-only observer attempted mutation: %s %s\n' "$name" "$*" >&2
        exit 125
    fi
fi
selected=false
if [[ "$mutation" = true && -n ${LIFECYCLE_EVENTS:-} ]]; then
    count=0
    [[ ! -f "$LIFECYCLE_EVENTS" ]] || count=$(wc -l < "$LIFECYCLE_EVENTS")
    count=$((count + 1))
    {
        printf '%s' "$name"
        printf ' %q' "$@"
        printf '\n'
    } >> "$LIFECYCLE_EVENTS"
    [[ "$count" != "${LIFECYCLE_FAULT_AT:-0}" ]] || selected=true
fi
if [[ "$mutation" != true || -z ${LIFECYCLE_EVENTS:-} ]]; then exec "$real" "$@"; fi
if [[ "$selected" = true && ${LIFECYCLE_FAULT_MODE:-} = before ]]; then exit 125; fi
if [[ "$name" = ssh ]]; then
    printf 'setup-start|%s\n' "${EPOCHREALTIME:-$SECONDS}" >> "$LIFECYCLE_EVENTS.setup-times"
fi
result=0
"$real" "$@" || result=$?
if [[ "$name" = ssh ]]; then
    printf 'setup-end|%s|%s\n' "${EPOCHREALTIME:-$SECONDS}" "$result" >> "$LIFECYCLE_EVENTS.setup-times"
fi
if ((result != 0)); then exit "$result"; fi
if [[ "$selected" = true ]]; then
    case "${LIFECYCLE_FAULT_MODE:-}" in
        after) exit 125 ;;
        barrier)
            # FIFO rendezvous, no timing-based interruption. The controller
            # kills the CLI while this child is paused after the real mutation.
            printf 'ready\n' > "$LIFECYCLE_READY"
            IFS= read -r release < "$LIFECYCLE_RELEASE"
            [[ "$release" = release ]] || exit 125
            exit 125
            ;;
    esac
fi
