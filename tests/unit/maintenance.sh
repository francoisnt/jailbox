#!/bin/bash
# Recovery must inventory the temporary maintenance home independently of
# the persistent home or any launch configuration.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/convergence-fixture.sh
source "$ROOT/tests/lib/convergence-fixture.sh"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
state=${GENERATION%/*}
(umask 077; mkdir -p "$state")
chmod 700 "$state"
normal="$CONVERGENCE_ENGINE/volume.$PREFIX-home"
maintenance="$CONVERGENCE_ENGINE/volume.$PREFIX-maintenance-home"
: > "$CONVERGENCE_LOG"
if JAILBOX_CONFIG_GIT_RELAY=off launch up-maintain > "$FIXTURE/out" 2> "$FIXTURE/err"; then
    fail 'maintenance without relay accepted'
fi
grep -q 'maintenance mode requires the Git relay' "$FIXTURE/err"
[[ ! -s "$CONVERGENCE_LOG" ]]
printf 'true\n' > "$maintenance"
printf 'maintenance receipt\n' > "$state/maintenance-home-setup-complete"
chmod 600 "$state/maintenance-home-setup-complete"
[[ $(launch status) = stopped ]]
printf 'false\n' > "$normal"
printf 'persistent receipt\n' > "$state/home-setup-complete"
chmod 600 "$state/home-setup-complete"
JAILBOX_CONFIG_EPHEMERAL_HOME=invalid launch stop
[[ ! -e "$maintenance" && ! -e "$state/maintenance-home-setup-complete" ]]
[[ $(cat "$normal") = false && $(cat "$state/home-setup-complete") = 'persistent receipt' ]]
printf 'true\n' > "$maintenance"
JAILBOX_CONFIG_EPHEMERAL_HOME=invalid launch --clean
[[ ! -e "$normal" && ! -e "$maintenance" && ! -e "$state" ]]
[[ $(launch status) = absent ]]
printf 'PASS: maintenance refusal, temporary home inventory, independent recovery and clean\n'
