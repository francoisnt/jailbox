#!/bin/bash
# Stub local port probes while running every other operation in the actual core.
set -euo pipefail
case "${1:-} ${2:-}" in
    'dev select-ssh-port') printf '%s\n' "${CONVERGENCE_PORT:-50222}" ;;
    'dev check-ssh-port') printf '%s\n' "${CONVERGENCE_PORT_FREE:-true}" ;;
    *) exec "$CONVERGENCE_REAL_CORE" "$@" ;;
esac
