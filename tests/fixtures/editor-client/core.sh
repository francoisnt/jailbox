#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == --version ]]; then echo "jailbox ${FAKE_VERSION:-dev}"; exit "${FAKE_VERSION_STATUS:-0}"; fi
printf 'core:%s\n' "$1" >> "$FAKE_TRACE"
if [[ ${FAKE_WAIT:-} == true ]]; then exec sleep 10; fi
if [[ $1 == up && -n ${FAKE_INTERRUPT_MODULE:-} ]]; then
    # shellcheck source=src/host/core/commands/up.sh
    source "$FAKE_INTERRUPT_MODULE"
    # shellcheck disable=SC2329 # Invoked by the launch EXIT trap.
    rollback_launch() {
        echo cleaning
        sleep 0.5
        echo finished
    }
    arm_launch_rollback
    # shellcheck disable=SC2034 # Read by the interruption trap.
    LAUNCH_SETUP_ACTIVE=true
    echo ready
    while :; do :; done
fi
env -0 > "$FAKE_TRACE.$1.env"
case "$1" in
    up) printf 'up output\n'; exit "${FAKE_UP_STATUS:-0}" ;;
    connection-info) cat "$FAKE_RECORDS"; exit "${FAKE_CONNECTION_STATUS:-0}" ;;
    stop|reset|--clean|shell|exec|validate|status) exit "${FAKE_RESULT:-0}" ;;
    *) exit 98 ;;
esac
