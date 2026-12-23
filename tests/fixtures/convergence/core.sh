#!/bin/bash
# Stub local port probes while running every other operation in the actual core.
set -euo pipefail
case "${1:-} ${2:-}" in
    'dev select-ssh-port') printf '%s\n' "${CONVERGENCE_PORT:-50222}" ;;
    'dev check-ssh-port') printf '%s\n' "${CONVERGENCE_PORT_FREE:-true}" ;;
    'dev git-identity')
        if [[ ${CONVERGENCE_FAIL_IDENTITY:-} = true ]]; then printf partial; exit 42; fi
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
