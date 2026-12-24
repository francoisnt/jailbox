#!/bin/bash
# The release workflow switches to the Python entry point in 11.5.1.6.
set -euo pipefail
exec python3 "$(dirname "$0")/release_install.py" "$@"
