#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
fixture=$(mktemp -d)
fixture=$(cd "$fixture" && pwd -P)
trap 'rm -rf -- "$fixture"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
mkdir -p "$fixture/home/project" "$fixture/state" "$fixture/project" "$fixture/bin"
export HOME="$fixture/home" XDG_STATE_HOME="$fixture/state"
export JAILBOX_CONFIG_DEV_IMAGE=example.invalid/dev
validate_project_boundary() { (cd "$PROJECT_DIR" && "$ROOT/src/jailcore" validate); }
PROJECT_DIR=$HOME/project
validate_project_boundary || fail 'ordinary project beneath home refused'
PROJECT_DIR=$fixture/project
validate_project_boundary || fail 'project outside home refused'
for PROJECT_DIR in / "$fixture" "$HOME"; do
    if (validate_project_boundary) > "$fixture/out" 2> "$fixture/err"; then fail 'project contains HOME'; fi
    grep -q 'contains host HOME' "$fixture/err"
done
PROJECT_DIR=$fixture/project
for XDG_STATE_HOME in "$PROJECT_DIR/state" "$PROJECT_DIR/missing/state" "$PROJECT_DIR/../project/state"; do
    if (validate_project_boundary) > "$fixture/out" 2> "$fixture/err"; then fail 'project contains state'; fi
    grep -q 'contains jailbox runtime state' "$fixture/err"
done
ln -s "$PROJECT_DIR" "$fixture/alias"
ln -s "$fixture/alias/missing" "$fixture/dangling"
ln -s loop "$fixture/loop"
# Real CLI refuses before Podman inspection/mutation or credential generation.
# shellcheck disable=SC2016 # Expanded by the executable fixture, not this writer.
printf '#!/bin/bash\nprintf called >> "$BOUNDARY_ENGINE_LOG"\nexit 125\n' > "$fixture/bin/podman"
chmod 755 "$fixture/bin/podman"
export BOUNDARY_ENGINE_LOG=$fixture/engine
refuse() {
    local command=$1 home=$2 state=$3 diagnostic=$4
    if (cd "$PROJECT_DIR"; HOME="$home" XDG_STATE_HOME="$state" PATH="$fixture/bin:$PATH" "$ROOT/src/jailcore" "$command") > "$fixture/out" 2> "$fixture/err"; then
        fail "$command allowed unsafe home or state"
    fi
    grep -Fq "$diagnostic" "$fixture/err" || fail "$command did not report $diagnostic"
    [[ ! -e "$fixture/engine" && ! -e "$PROJECT_DIR/state" && ! -e "$PROJECT_DIR/missing" ]] || fail 'boundary refusal touched engine or state'
}
for command in validate up connection-info; do
    for path in "$PROJECT_DIR" "$fixture/alias"; do
        refuse "$command" "$path" "$fixture/state" 'contains host HOME'
        refuse "$command" "$HOME" "$path/state" 'contains jailbox runtime state'
    done
    refuse "$command" "$fixture/dangling" "$fixture/state" 'cannot resolve host HOME'
    refuse "$command" "$HOME" "$fixture/dangling" 'contains jailbox runtime state'
    refuse "$command" "$HOME" "$fixture/loop" 'cannot resolve runtime state'
done
printf 'PASS: home/state containment and failed resolution before engine or state changes\n'
