#!/bin/bash
# Stub local port probes and selected failures at the private core boundary.
set -euo pipefail
case "${1:-} ${2:-}" in
    'dev select-ssh-port') printf '%s\n' "${CONVERGENCE_PORT:-50222}" ;;
    'dev check-ssh-port') printf '%s\n' "${CONVERGENCE_PORT_FREE:-true}" ;;
    'dev resource')
        if [[ "$3" = home-remove && ${CONVERGENCE_FAIL_RECORD_REMOVAL:-} = true ]]; then exit 46; fi
        exec "$CONVERGENCE_REAL_CORE" "$@"
        ;;
    'dev launch-inputs')
        "$CONVERGENCE_REAL_CORE" "$@"
        if [[ ${CONVERGENCE_ADD_GIT:-} = true ]]; then mkdir -p "$3/.git"; fi
        if [[ -n "${CONVERGENCE_REPLACE_SETUP:-}" && -z "$6" ]]; then
            printf '# replaced during launch\n' >> "$3/$CONVERGENCE_REPLACE_SETUP"
        fi
        ;;
    *) exec "$CONVERGENCE_REAL_CORE" "$@" ;;
esac
