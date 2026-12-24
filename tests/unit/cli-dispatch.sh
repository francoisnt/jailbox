#!/bin/bash
# CLI syntax and frontend-only commands must not initialize machine modules.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/tool/libexec" "$tmp/tool/host" "$tmp/project"
cp "$ROOT/src/libexec/jailbox" "$tmp/tool/libexec/jailbox"
cp -R "$ROOT/src/host/frontend" "$tmp/tool/host/"
cli() { (cd "$tmp/project" && "$tmp/tool/libexec/jailbox" "$@"); }
cli --help > "$tmp/help"
grep -q -- --no-editor "$tmp/help"
cp "$ROOT/src/jailcore" "$tmp/tool/"
"$tmp/tool/jailcore" config-schema > "$tmp/schema"
if grep -q EDITOR "$tmp/schema"; then exit 1; fi
for args in unknown extra; do
    status=0
    case "$args" in
        unknown) "$tmp/tool/jailcore" nonexistent misleading ;;
        extra) "$tmp/tool/jailcore" validate misleading ;;
    esac > "$tmp/out" 2> "$tmp/error" || status=$?
    [[ "$status" = 2 && ! -s "$tmp/out" ]]
    grep -q '^Usage: jailcore ' "$tmp/error"
    if [[ $args = unknown ]]; then
        grep -Fxq 'Error: unknown command "nonexistent"' "$tmp/error"
    else
        grep -Fxq 'Error: unexpected argument: misleading' "$tmp/error"
    fi
done
cli init
[[ -f "$tmp/project/jailbox.conf" ]]
# Lookup inputs are data, including shell-looking text and array syntax.
# shellcheck disable=SC2016 # Shell syntax is deliberately literal input.
for command in '$(touch forbidden)' 'x[$(touch forbidden)]' --unknown; do
    status=0
    cli "$command" > "$tmp/out" 2> "$tmp/error" || status=$?
    [[ "$status" = 2 && ! -e "$tmp/project/forbidden" ]]
done
for args in repeated misplaced missing unexpected; do
    status=0
    case "$args" in
        repeated) cli --config one --config two ;;
        misplaced) cli --no-editor --config one ;;
        missing) cli --config ;;
        unexpected) cli --no-editor extra ;;
    esac > "$tmp/out" 2> "$tmp/error" || status=$?
    [[ "$status" = 2 ]]
done
# Every declared command except file-driven launch/validation rejects --config
# before attempting to load core (which is deliberately absent in this fixture).
frontend=$(python3 "$ROOT/scripts/lib/public_api.py" --list frontend)
mapfile -t CLI_FRONTEND_COMMANDS <<< "$frontend"
for command in "${CLI_FRONTEND_COMMANDS[@]}"; do
    case "$command" in --no-editor|validate|exec|shell) continue ;; esac
    status=0
    cli --config selected.conf "$command" > "$tmp/out" 2> "$tmp/error" || status=$?
    [[ "$status" = 2 ]]
    grep -Fq -- "--config cannot be used with $command" "$tmp/error"
done
# The retired environment override must not be validated by local init/help.
JAILBOX_EDITOR=invalid EDITOR=invalid cli --help > /dev/null
printf 'PASS: frontend-only loading, declared help/schema, and strict CLI syntax\n'
