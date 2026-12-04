#!/bin/bash
# Portable discovery currently schedules shell entrypoints; assertions are Python.
set -euo pipefail
exec python3 -I "$(dirname "${BASH_SOURCE[0]}")/relay-fixtures.py"
