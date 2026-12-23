#!/bin/bash
# Exercise Bash-to-Go configuration handoff and shell declaration validation.
# shellcheck disable=SC2030,SC2031
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"

PASSED=0
FAILED=0

pass() { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail() { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

fixture_dir() {
    local dir

    dir=$(mktemp -d)
    (cd "$dir" && pwd -P)
}

test_exclusivity_and_notice() {
    local dir output

    dir=$(fixture_dir)
    printf 'DEV_IMAGE=fromfile\n' > "$dir/jailbox.conf"
    output=$(
        (
            PROJECT_DIR="$dir"
            apply_config_defaults
            export JAILBOX_CONFIG_DEV_TARGET_STAGE=dev
            load_environment_config
            [ -z "$DEV_IMAGE" ] || die "file value leaked into environment configuration"
        ) 2>&1
    ) || {
        fail "environment configuration excludes the file (got: $output)"
        rm -rf "$dir"
        return 0
    }
    pass "environment configuration excludes the file"
    [[ -z "$output" ]] || fail "machine configuration must not inspect or report a file"

    # A malformed file must not matter when environment configuration is
    # present: the file is not read at all.
    printf 'UNKNOWN=value\n' > "$dir/jailbox.conf"
    if (
        PROJECT_DIR="$dir"
        apply_config_defaults
        export JAILBOX_CONFIG_DEV_TARGET_STAGE=dev
        load_environment_config
    ) >/dev/null 2>&1; then
        pass "malformed file ignored when environment configuration is present"
    else
        fail "malformed file ignored when environment configuration is present"
    fi

    # Without the file, environment configuration is complete on its own: no
    # initialization anchor is required.
    rm "$dir/jailbox.conf"
    if (
        PROJECT_DIR="$dir"
        apply_config_defaults
        export JAILBOX_CONFIG_DEV_TARGET_STAGE=dev
        load_environment_config up
    ) >/dev/null 2>&1; then
        pass "environment configuration needs no jailbox.conf anchor"
    else
        fail "environment configuration needs no jailbox.conf anchor"
    fi
    rm -rf "$dir"
}

test_unexported_not_interface() {
    local dir

    dir=$(fixture_dir)
    printf 'DEV_IMAGE=fromfile\n' > "$dir/jailbox.conf"
    if (
        PROJECT_DIR="$dir"
        apply_config_defaults
        # shellcheck disable=SC2034 # An unexported name must not be consumed.
        JAILBOX_CONFIG_DEV_IMAGE=shadow
        load_environment_config >/dev/null 2>&1
        [ -z "$DEV_IMAGE" ]
    ); then
        pass "unexported shell variables are not part of the interface"
    else
        fail "unexported shell variables are not part of the interface"
    fi
    rm -rf "$dir"
}

test_declaration_integrity() {
    if (
        CONFIG_SCALAR_KEYS+=(EGRESS_ALLOW)
        validate_public_api_declaration
    ) >/dev/null 2>&1; then
        fail "duplicate declaration class rejected"
    else
        pass "duplicate declaration class rejected"
    fi
    if (
        CONFIG_SCALAR_KEYS+=(NEW_KEY)
        validate_public_api_declaration
    ) >/dev/null 2>&1; then
        fail "declared key without default rejected"
    else
        pass "declared key without default rejected"
    fi
    if (
        CONFIG_DEFAULTS+=("STRAY=")
        validate_public_api_declaration
    ) >/dev/null 2>&1; then
        fail "default without declared key rejected"
    else
        pass "default without declared key rejected"
    fi
    if (
        FRONTEND_SCALAR_KEYS+=(DEV_IMAGE)
        validate_public_api_declaration
    ) >/dev/null 2>&1; then
        fail "machine/frontend overlap rejected"
    else
        pass "machine/frontend overlap rejected"
    fi
    if (
        CONFIG_SCALAR_KEYS+=(EGRESS_ALLOW_0)
        CONFIG_DEFAULTS+=("EGRESS_ALLOW_0=")
        validate_public_api_declaration
    ) >/dev/null 2>&1; then
        fail "indexed-member key collision rejected"
    else
        pass "indexed-member key collision rejected"
    fi
    if validate_public_api_declaration >/dev/null 2>&1; then
        pass "shipped declaration passes integrity checks"
    else
        fail "shipped declaration passes integrity checks"
    fi
}

main() {
    (
        # shellcheck disable=SC2016 # Must cross as literal data.
        export JAILBOX_CONFIG_MEMORY_LIMIT='' JAILBOX_CONFIG_DEV_IMAGE='  $(false), **  '
        export JAILBOX_CONFIG_READONLY_PATHS_1='a, b' JAILBOX_CONFIG_READONLY_PATHS_0=' trailing '
        load_environment_config
        # shellcheck disable=SC2016
        [[ "$DEV_IMAGE" = '  $(false), **  ' && -z "$MEMORY_LIMIT" &&
           "${READONLY_PATHS[0]}" = ' trailing ' && "${READONLY_PATHS[1]}" = 'a, b' ]]
    )
    test_exclusivity_and_notice
    test_unexported_not_interface
    test_declaration_integrity

    echo ""
    if [ "$FAILED" -eq 0 ]; then
        echo "environment config tests: $PASSED passed"
    else
        echo "environment config tests: $PASSED passed, $FAILED failed"
        exit 1
    fi
}

main "$@"
