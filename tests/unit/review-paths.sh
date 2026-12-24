#!/bin/bash
set -euo pipefail
# The machine interface receives only exported configuration.
unset JAILBOX_CONFIG_UNKNOWN
# shellcheck disable=SC2034
JAILBOX_CONFIG_UNKNOWN=ignored
exec python3 -B "$(dirname "${BASH_SOURCE[0]}")/review-paths.py"
