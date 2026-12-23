#!/bin/bash
# Declaration additions must propagate to generic consumers and fail at every
# incomplete per-member mapping. No runtime engine is needed for these checks.
# shellcheck disable=SC2030,SC2031 # Mutations intentionally stay in subshells.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# Sourcing the public contract declares data without loading implementation
# functions or changing runtime configuration and parsed option state.
(
    before=$(declare -F)
    DEV_IMAGE=untouched CONFIG_PATH_ARG=untouched
    # shellcheck source=src/public-api.sh
    source "$ROOT/src/public-api.sh"
    [[ $(declare -F) = "$before" && "$DEV_IMAGE" = untouched && "$CONFIG_PATH_ARG" = untouched ]]
    [[ ! -v CONFIG_SCALAR_KEY_SET ]]
)
# shellcheck source=src/public-api.sh
source "$ROOT/src/public-api.sh"
# shellcheck source=src/host/api-support.sh
source "$ROOT/src/host/api-support.sh"
initialize_public_api_lookups
# shellcheck source=tests/lib/lifecycle-matrix.sh
source "$ROOT/tests/lib/lifecycle-matrix.sh"
# shellcheck source=tests/lib/lifecycle-jobs.sh
source "$ROOT/tests/lib/lifecycle-jobs.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }

validate_documented_keys() {
    # shellcheck disable=SC2034 # Both arrays are consumed through namerefs.
    local -a documented_keys=() declared_keys=("${CONFIG_SCALAR_KEYS[@]}" "${CONFIG_ARRAY_KEYS[@]}" "${FRONTEND_SCALAR_KEYS[@]}")
    # shellcheck disable=SC2034
    mapfile -t documented_keys < <(awk -F '`' '/^\| `[A-Z][A-Z0-9_]*` \|/ {print $2 "=" $0}' "$ROOT/docs/development.md")
    public_api_validate_mapping 'documented configuration keys' declared_keys documented_keys
}
validate_documented_keys
expect_failure() {
    local expected="$1"
    shift
    if ("$@") > "$tmp/error" 2>&1; then fail "accepted $expected"; fi
    grep -Fq -- "$expected" "$tmp/error" || { cat "$tmp/error" >&2; fail "wrong diagnostic for $expected"; }
}

# The same contract applies to both representations, including empty defaults
# and values containing '='. No table is interpreted as shell code.
# shellcheck disable=SC2034 # Tables are consumed by name.
test_mapping_forms() {
    local -a members=(FIRST SECOND) entries=('FIRST=a=b' 'SECOND=')
    local -A mapping=([FIRST]='a=b' [SECOND]='')
    public_api_validate_mapping example members entries allow-empty
    public_api_validate_mapping example members mapping allow-empty
    expect_failure "empty mapping 'SECOND'" public_api_validate_mapping example members entries
    expect_failure "empty mapping 'SECOND'" public_api_validate_mapping example members mapping
    mapping[SECOND]=value
    public_api_validate_mapping example members mapping
    mapping[EXTRA]=value
    expect_failure "undeclared mapping 'EXTRA'" public_api_validate_mapping example members mapping
    entries=('FIRST=a=b' malformed)
    expect_failure "invalid entry 'malformed'" public_api_validate_mapping example members entries
    expect_failure "missing mapping table 'ABSENT_MAPPING'" public_api_validate_mapping example members ABSENT_MAPPING
    [[ $(cat "$tmp/error") = "Error: public API: example: missing mapping table 'ABSENT_MAPPING'" ]] || fail 'missing table emitted an extra diagnostic'
}
test_mapping_forms

missing_help() { CLI_OTHER_COMMANDS+=(sample); initialize_public_api_lookups; }
expect_failure "CLI help: missing mapping 'sample'" missing_help
missing_default() { FRONTEND_SCALAR_KEYS+=(SAMPLE); validate_public_api_declaration; }
expect_failure "frontend defaults: missing mapping 'SAMPLE'" missing_default
duplicate_help() { CLI_HELP+=("up=duplicate"); validate_public_api_declaration; }
expect_failure "CLI help: duplicate mapping 'up'" duplicate_help
unknown_help() { CLI_HELP+=("sample=unknown"); validate_public_api_declaration; }
expect_failure "CLI help: undeclared mapping 'sample'" unknown_help
unknown_argument_command() { CLI_ARGUMENT_COMMANDS+=(sample); validate_public_api_declaration; }
expect_failure "argument command 'sample' is undeclared" unknown_argument_command
add_command() {
    CLI_LIFECYCLE_COMMANDS+=(sample)
    CLI_HELP+=("sample=Sample command")
    initialize_public_api_lookups
}
missing_lifecycle_contract() { add_command; lifecycle_jobs; }
expect_failure "lifecycle command contracts: missing mapping 'sample'" missing_lifecycle_contract
missing_fault_scenarios() {
    add_command
    LIFECYCLE_COMMAND_CONTRACTS[sample]=stop
    lifecycle_jobs
}
expect_failure "lifecycle fault scenarios: missing mapping 'sample'" missing_fault_scenarios
missing_fault_requirements() {
    LIFECYCLE_FAULT_SCENARIOS[up]+=' unsupported'
    lifecycle_jobs
}
expect_failure "missing fault requirements for 'up:unsupported'" missing_fault_requirements
unknown_lifecycle_contract() { LIFECYCLE_COMMAND_CONTRACTS[up]=unknown; lifecycle_fixed_cases; }
expect_failure "unknown lifecycle contract for 'up'" unknown_lifecycle_contract
duplicate_category() { CLI_OTHER_COMMANDS+=(up); initialize_public_api_lookups; }
expect_failure "duplicate declaration 'up'" duplicate_category

missing_documentation() { CONFIG_SCALAR_KEYS+=(SAMPLE); validate_documented_keys; }
expect_failure "documented configuration keys: missing mapping 'SAMPLE'" missing_documentation

(
    add_command
    LIFECYCLE_COMMAND_CONTRACTS[sample]=stop
    LIFECYCLE_FAULT_SCENARIOS[sample]='false true'
    lifecycle_fixed_cases > "$tmp/cases"
    grep -Fxq 'absent.sample' "$tmp/cases"
    lifecycle_jobs > "$tmp/jobs"
    grep -Fxq 'fault.sample.true|fault|sample|true' "$tmp/jobs"
)
(
    CLI_OTHER_COMMANDS+=(sample)
    CLI_HELP+=("sample=Sample command")
    initialize_public_api_lookups
    is_cli_flag_allowed sample
    lifecycle_fixed_cases > "$tmp/cases"
    if grep -Fq '.sample' "$tmp/cases"; then fail 'non-lifecycle command entered matrix'; fi
)
printf 'PASS: public API additions propagate and incomplete mappings fail\n'

