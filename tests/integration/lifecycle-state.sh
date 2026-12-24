#!/bin/bash
# 11.5.1.7 owns retiring this bridge while preserving the direct sample command.
set -euo pipefail
exec python3 "$(dirname "$0")/lifecycle-state.py" "$@"
