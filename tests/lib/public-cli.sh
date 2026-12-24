#!/bin/bash
# Shell assertions for public CLI suites. Python owns the disposable tools.
# shellcheck disable=SC2034,SC2154 # Callers provide snapshots and consume fixture values.
FIXTURE=$(mktemp -d)
FIXTURE=$(cd "$FIXTURE" && pwd -P)
trap 'rm -rf "$FIXTURE"' EXIT
python3 -B "$ROOT/tests/lib/cli_fixture.py" "$FIXTURE" "$@" > "$FIXTURE/environment"
mapfile -d '' -t entries < "$FIXTURE/environment"
PREFIX=${entries[-1]}
unset 'entries[-1]'
export "${entries[@]}"
HASH=${PREFIX##*-}
GENERATION=$CONVERGENCE_GENERATION
CONVERGENCE_RUNTIME=$ROOT/src
frontend() { (cd "$FIXTURE/project" && "$ROOT/src/libexec/jailbox" "$@"); }
launch() { (cd "$FIXTURE/project" && "${CONVERGENCE_CLI:-$CONVERGENCE_RUNTIME/jailcore}" "$@"); }
expect_success() {
    if ! launch up > "$FIXTURE/output" 2>&1; then cat "$FIXTURE/output"; exit 1; fi
}
expect_failure() {
    if launch up > "$FIXTURE/stdout" 2> "$FIXTURE/output"; then
        echo 'unexpected convergence success'
        cat "$FIXTURE/stdout" "$FIXTURE/output"
        exit 1
    fi
    if ! grep -q "$1" "$FIXTURE/output" || grep -q 'Sandbox is ready' "$FIXTURE/stdout"; then
        cat "$FIXTURE/stdout" "$FIXTURE/output"
        exit 1
    fi
}
snapshot() {
    find "$CONVERGENCE_ENGINE" "$XDG_STATE_HOME" -type f -exec cksum {} + | LC_ALL=C sort
}
assert_no_mutation() {
    [[ "$before" == "$(snapshot)" ]]
    if grep -Eq '^(run|start|stop|rm|sync|network create|volume create)' "$CONVERGENCE_LOG"; then
        echo 'refusal mutated state'; cat "$CONVERGENCE_LOG"; exit 1
    fi
}

