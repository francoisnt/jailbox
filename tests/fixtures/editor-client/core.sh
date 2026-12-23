#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == --version ]]; then echo "jailbox ${FAKE_VERSION:-dev}"; exit "${FAKE_VERSION_STATUS:-0}"; fi
printf 'core:%s\n' "$1" >> "$FAKE_TRACE"
if [[ ${FAKE_WAIT:-} == true ]]; then exec sleep 10; fi
if [[ $1 == up && ${FAKE_INTERRUPT:-} == true ]]; then
    # shellcheck disable=SC2329 # Invoked by the signal trap.
    interrupt() {
        trap '' HUP INT TERM
        echo 'home setup was interrupted' >&2
        echo cleaning
        sleep 0.5
        echo finished
        exit 1
    }
    trap interrupt HUP INT TERM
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
