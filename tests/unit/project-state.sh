#!/bin/bash
set -euo pipefail

TEST_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$TEST_DIR/../.." && pwd)"

fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
fixture=$(cd "$fixture" && pwd -P)
mkdir "$fixture/project"
cd "$fixture/project"
prefix=$(python3 -I -B "$JAILBOX_DIR/tests/lib/project_identity.py" "$PWD")
export XDG_STATE_HOME="$fixture/state"
instructions=$("$JAILBOX_DIR/src/jailcore" ssh-config)
grep -Fq "Include \"$XDG_STATE_HOME/jailbox/projects/${prefix##*-}/ssh-generation/ssh_config\"" <<< "$instructions"
[[ ! -e "$XDG_STATE_HOME" ]]
printf 'PASS: SSH instructions use the project directory under XDG state without creating it\n'
