#!/bin/bash
# Join the standard gate logging before handing off to the Python fixture.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)
# shellcheck source=tests/lib/logging.sh
source "$ROOT/tests/lib/logging.sh"
test_log_entrypoint "$ROOT/tests/e2e/relay.sh" "$@"
suite=system
[[ ${1:-} != --prepare-only ]] || suite=prepare
test_suite_directory "$ROOT" relay "$suite" || exit 1
exec python3 -I "$ROOT/tests/e2e/relay.py" --log-dir "$TEST_SUITE_LOG_DIR" "$@"
