#!/bin/bash
# Verify lifecycle membership, fault selection and required operation counts.
# Tagged Go tests exercise the fault points with real filesystem mutations.
set -Eeuo pipefail
TEST_CASE=setup
trap 'printf "FAIL [%s] line %s: %s\n" "$TEST_CASE" "$LINENO" "$BASH_COMMAND" >&2' ERR
pass() { printf 'PASS: %s\n' "$TEST_CASE"; }
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
FIXTURE=$(mktemp -d)
FIXTURE=$(cd "$FIXTURE" && pwd -P)
trap 'rm -rf "$FIXTURE"' EXIT
mkdir -p "$FIXTURE/state"
# shellcheck source=tests/lib/lifecycle-assertions.sh
source "$ROOT/tests/lib/lifecycle-assertions.sh"
# shellcheck source=tests/lib/lifecycle-runtime-faults.sh
source "$ROOT/tests/lib/lifecycle-runtime-faults.sh"
TEST_CASE='unknown fault fixtures fail before constructing any state'
construct() { printf 'unexpected construction\n' > "$FIXTURE/constructed"; }
matrix_die() { printf '%s\n' "$*" >&2; exit 1; }
for command in "${CLI_LIFECYCLE_COMMANDS[@]}" unmapped; do
    if (fault_baseline "$command" unsupported) > "$FIXTURE/error" 2>&1; then
        exit 1
    fi
    grep -Fxq "No starting state defined for $command:unsupported" "$FIXTURE/error"
    [[ ! -e "$FIXTURE/constructed" ]]
done
unset -f construct matrix_die
pass

TEST_CASE='port record fixtures leave state creation to fresh launch and seed a stale resume preference'
# shellcheck disable=SC2030 # Independent fixture scope.
(
    PROJECT="$FIXTURE/port-project" STATE="$FIXTURE/port-state"
    construct() {
        case "$1" in
            home-false-false) ;;
            stopped-egress)
                mkdir -m 700 "$STATE"
                printf '65535\n' > "$STATE/ssh-port"
                chmod 600 "$STATE/ssh-port"
                ;;
            *) exit 1 ;;
        esac
    }
    matrix_die() { printf '%s\n' "$*" >&2; exit 1; }
    fault_baseline up false
    [[ ! -e "$STATE" ]]
    fault_baseline up resume
    grep -Fxq '65534' "$STATE/ssh-port"
)
pass

TEST_CASE='port record follows the launch result and the record write boundary'
# shellcheck disable=SC2030 # Independent fixture scope.
(
    STATE="$FIXTURE/port-result-state" LOG="$FIXTURE/port-result-log" CASE_KEY=write
    mkdir -p "$STATE" "$LOG/$CASE_KEY"
    published_ssh_port() { printf '61357\n'; }
    matrix_die() { printf '%s\n' "$*" >&2; exit 1; }
    network_event='resource internal-network'
    write_event='resource store-ssh-port'

    assert_fault_ssh_port_record "$network_event" before 125 ''
    if (assert_fault_ssh_port_record "$network_event" before 0 '') > "$FIXTURE/port-error" 2>&1; then exit 1; fi
    grep -Fq 'launch did not store its published SSH port' "$FIXTURE/port-error"
    printf '61357\n' > "$STATE/ssh-port"
    assert_fault_ssh_port_record "$network_event" before 0 ''
    if (assert_fault_ssh_port_record "$network_event" barrier 137 '') > "$FIXTURE/port-error" 2>&1; then exit 1; fi
    grep -Fq 'launch wrote a port record before publication' "$FIXTURE/port-error"

    printf 'Warning: could not store local SSH port 61357\n' > "$LOG/$CASE_KEY/command"
    printf '65535\n' > "$STATE/ssh-port"
    assert_fault_ssh_port_record "$network_event" barrier 137 65535
    assert_fault_ssh_port_record "$write_event" before 0 65535
    printf '61357\n' > "$STATE/ssh-port"
    assert_fault_ssh_port_record "$write_event" after 0 65535
    : > "$LOG/$CASE_KEY/command"
    assert_fault_ssh_port_record "$write_event" barrier 137 65535
)
pass

TEST_CASE='fault inventory counts a home without a container'
# shellcheck disable=SC2030 # Independent fixture scope.
(
    PREFIX=fixture NETWORK=fixture-net HOME_VOLUME=fixture-home
    exists() { [[ "$1:$2" = volume:fixture-home ]]; }
    [[ $(fault_inventory) = stopped ]]
)
pass

TEST_CASE='forwarding attachment checks distinguish retired and starting services'
# shellcheck disable=SC2030 # Fixture environment and mocked commands are intentionally isolated.
(
    PREFIX=fixture-dev STATE="$FIXTURE/state" GENERATION="$FIXTURE/generation"
    mkdir -p "$GENERATION"
    printf 'fixture-id\n' > "$GENERATION/container-id"
    : > "$GENERATION/ssh_config"
    unset JAILBOX_CONFIG_EGRESS_ALLOW_0 JAILBOX_CONFIG_HOME_SETUP_SCRIPT
    exists() { [[ "$1:$2" = container:fixture-dev ]]; }
    podman() {
        case "${*: -1}" in
            '{{.State.Running}}') printf 'true\n' ;;
            '{{.Id}}') printf 'fixture-id\n' ;;
            *) return 1 ;;
        esac
    }
    ssh() { return 0; }
    matrix_die() { printf '%s\n' "$*" >&2; exit 1; }
    # Every other readiness condition succeeds; only the retired service
    # differs. Preserve the distinction between inventory and attachment.
    JAILBOX_CONFIG_GIT_RELAY=off
    [[ $(fault_attachment) = allow ]]
    for mode in hold direct; do
        JAILBOX_CONFIG_GIT_RELAY=$mode
        [[ $(fault_attachment) = refuse ]]
    done

    # The explicit live check can succeed even before socket files are
    # observable; the case name has no bearing on the selected check.
    JAILBOX_CONFIG_GIT_RELAY=hold
    CASE_KEY=renamed-resume
    live_root="$FIXTURE/live-root"
    mkdir -p "$live_root/src/libexec"
    printf '#!/bin/bash\nprintf "challenge expected\\n"\n' > "$live_root/src/libexec/jailbox-core"
    chmod 755 "$live_root/src/libexec/jailbox-core"
    probe_result=expected
    ssh() {
        case "${*: -1}" in
            true) return 0 ;;
            '/usr/local/lib/jailbox/jailbox-container dev probe challenge') printf '%s\n' "$probe_result" ;;
            *) return 1 ;;
        esac
    }
    sleep() { :; }
    [[ $(fault_attachment) = refuse ]]
    [[ $(ROOT="$live_root" fault_attachment live-forwarding) = allow ]]
    probe_result=wrong
    [[ $(ROOT="$live_root" fault_attachment live-forwarding) = refuse ]]
)
pass

TEST_CASE='independent fault coverage rejects each missing operation'
# Deliberately authored fixtures, never generated from the coverage requirements.
cp "$ROOT/tests/fixtures/lifecycle-matrix/up.trace" "$FIXTURE/up-trace"
cp "$ROOT/tests/fixtures/lifecycle-matrix/cleanup.trace" "$FIXTURE/cleanup-trace"
for scenario in up:false up:none up:new-ephemeral up:resume up:plain-network up:home-setup \
    up:git-relay-new up:git-relay-existing up:git-relay-repair up:git-relay-resume stop:false stop:true reset:false --clean:false --clean:true --clean:git-relay; do
    command=${scenario%:*}; policy=${scenario#*:}
    if [[ "$policy" = git-relay-new || "$policy" = git-relay-existing || "$policy" = git-relay-repair ]]; then
        : > "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'resource relay-directory' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'resource git-clone' >> "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'resource unpublished-clone' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'resource git-prepare' \
            'resource path-policy-file' >> "$FIXTURE/coverage"
        if [[ "$policy" != git-relay-existing ]]; then
            printf '%s\n' 'resource review-remote-creation' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'resource development-container' >> "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'resource publish' \
                'resource start' >> "$FIXTURE/coverage"
        fi
        remote_event='resource sandbox-local-remote-configuration'
        printf '%s\n' "$remote_event" >> "$FIXTURE/coverage"
        lifecycle_fault_event_applies "$command" "$policy" "$remote_event"
    elif [[ "$policy" = git-relay-resume ]]; then
        printf '%s\n' 'resource retire' 'resource git-quiesce' \
            'resource publish' \
            'resource development-start' 'resource start' > "$FIXTURE/coverage"
    elif [[ "$policy" = git-relay ]]; then
        printf '%s\n' 'resource remove container jailbox-project-abc' 'resource git-clean' \
            'resource state-removal' > "$FIXTURE/coverage"
    elif [[ "$policy" = resume ]]; then
        printf '%s\n' 'resource proxy-start' 'resource development-start' > "$FIXTURE/coverage"
    elif [[ "$policy" = plain-network ]]; then
        printf '%s\n' 'resource plain-network' > "$FIXTURE/coverage"
    elif [[ "$policy" = home-setup ]]; then
        printf '%s\n' 'resource setup-recipient' 'resource setup-execution' \
            'resource setup-record-publication' > "$FIXTURE/coverage"
    elif [[ "$policy" = new-ephemeral ]]; then
        grep -E -- '^resource (development-container|launch-write-probes|proxy-session-configuration)$' "$FIXTURE/up-trace" > "$FIXTURE/coverage"
        printf '%s\n' 'resource home-creation-and-ownership' >> "$FIXTURE/coverage"
    elif [[ "$command" = reset ]]; then
        printf '%s\n' 'resource remove volume jailbox-project-abc-home' 'resource setup-record-removal' \
            'resource ssh-removal' > "$FIXTURE/coverage"
    elif [[ "$policy" = true ]]; then
        printf '%s\n' 'resource remove volume jailbox-project-abc-home' > "$FIXTURE/coverage"
        if [[ "$command" = stop ]]; then
            printf '%s\n' 'resource ssh-removal' >> "$FIXTURE/coverage"
        fi
    elif [[ "$command" = up ]]; then
        cp "$FIXTURE/up-trace" "$FIXTURE/coverage"
        if [[ "$policy" != false ]]; then
            printf '%s\n' 'resource home-creation-and-ownership' >> "$FIXTURE/coverage"
        fi
    else
        cp "$FIXTURE/cleanup-trace" "$FIXTURE/coverage"
        if [[ "$command" = --clean ]]; then
            printf '%s\n' 'resource remove volume jailbox-project-abc-home' >> "$FIXTURE/coverage"
            printf '%s\n' 'resource remove image jailbox-project-abc-image' 'resource remove image jailbox-project-abc-proxy' \
                'resource state-removal' >> "$FIXTURE/coverage"
        else
            printf '%s\n' 'resource ssh-removal' >> "$FIXTURE/coverage"
        fi
    fi
    lifecycle_require_fault_coverage "$FIXTURE/coverage" "$command" "$policy"
    for ((point=1; point<=$(wc -l < "$FIXTURE/coverage"); point++)); do
        sed "${point}d" "$FIXTURE/coverage" > "$FIXTURE/reduced"
        # Preserve the total with an unrelated mutation: counts alone cannot pass.
        printf '%s\n' 'resource unrelated' >> "$FIXTURE/reduced"
        if lifecycle_require_fault_coverage "$FIXTURE/reduced" "$command" "$policy" > "$FIXTURE/coverage-error" 2>&1; then
            printf 'FAIL: accepted missing %s operation %s\n' "$scenario" "$point" >&2; exit 1
        fi
        grep -q 'Missing fault coverage' "$FIXTURE/coverage-error"
    done
done
# Duplicating the proxy launch must not replace development-container coverage.
sed '/development-container/d' "$FIXTURE/up-trace" > "$FIXTURE/reduced"
printf '%s\n' 'resource proxy-container' >> "$FIXTURE/reduced"
if lifecycle_require_fault_coverage "$FIXTURE/reduced" up false 2>/dev/null; then exit 1; fi
if lifecycle_require_fault_coverage "$FIXTURE/up-trace" up true 2>/dev/null; then exit 1; fi
cp "$FIXTURE/up-trace" "$FIXTURE/extended"
printf '%s\n' 'resource additional-state' >> "$FIXTURE/extended"
lifecycle_require_fault_coverage "$FIXTURE/extended" up false
pass

TEST_CASE='runtime rejects reduced traces before publishing expected cases'
(
    # shellcheck source=tests/lib/lifecycle-runtime-faults.sh
    source "$ROOT/tests/lib/lifecycle-runtime-faults.sh"
    LOG="$FIXTURE/guard-log"
    mkdir "$LOG"
    matrix_case_begin() { CASE_KEY="$1"; mkdir -p "$LOG/$CASE_KEY"; }
    fault_baseline() { :; }
    expect_success() { printf '%s\n' 'resource state-directories' > "$LIFECYCLE_EVENTS"; }
    matrix_die() { exit 42; }
    matrix_case_pass() { touch "$LOG/passed"; }
    run_mutation_faults up false
) > "$FIXTURE/guard-error" 2>&1 && result=0 || result=$?
[[ "$result" = 42 && ! -e "$FIXTURE/guard-log/passed" && ! -e "$FIXTURE/guard-log/expected-faults" ]]
grep -q 'Missing fault coverage' "$FIXTURE/guard-error"
pass

TEST_CASE='state diagnostics accept rewording and reject unrelated records'
printf '%s\n' 'fixture-dev remains running (cleanup incomplete)' > "$FIXTURE/diagnosis"
lifecycle_reports_state "$FIXTURE/diagnosis" fixture-dev running
printf '%s\n' 'fixture-dev: stopped' 'fixture-dev-proxy: running' > "$FIXTURE/diagnosis"
if lifecycle_reports_state "$FIXTURE/diagnosis" fixture-dev running; then echo "FAIL: $TEST_CASE" >&2; exit 1; fi
pass

# The catalog is consumed by multiple later interfaces. Reject malformed or
# duplicate keys and inconsistent policy/recovery combinations at the boundary.
# shellcheck source=tests/lib/lifecycle-matrix.sh
source "$ROOT/tests/lib/lifecycle-matrix.sh"
TEST_CASE='stdin-consuming child cannot drain the case catalog'
consume_row_stdin() {
    local IFS='|'
    cat >> "$FIXTURE/consumed-input"
    printf '%s\n' "$*" >> "$FIXTURE/visited-rows"
}
printf 'caller input\n' > "$FIXTURE/caller-input"
lifecycle_matrix_rows > "$FIXTURE/expected-rows"
lifecycle_each_row consume_row_stdin < "$FIXTURE/caller-input"
cmp "$FIXTURE/caller-input" "$FIXTURE/consumed-input"
cmp "$FIXTURE/expected-rows" "$FIXTURE/visited-rows"
pass

declare -A seen=()
while IFS='|' read -r key mode policy requested up status attachment recovery retained stopped extra; do
    TEST_CASE="catalog row $key"
    [[ "$key" =~ ^[a-z][a-z0-9-]*$ && -z "$extra" ]]
    [[ -z ${seen[$key]-} ]]
    seen[$key]=true
    [[ "$mode" = plain || "$mode" = egress ]]
    [[ "$requested" = true || "$requested" = false ]]
    [[ "$policy" =~ ^(none|legacy|false|true|empty|corrupt|newline)$ ]]
    [[ "$up" = success || "$up" = refuse ]]
    [[ "$status" =~ ^(absent|running|stopped)$ ]]
    [[ "$attachment" = allow || "$attachment" = refuse ]]
    [[ "$recovery" =~ ^(none|stop|reset)$ ]]
    [[ "$retained" =~ ^(new|keep|delete)$ ]]
    [[ "$stopped" = absent || "$stopped" = stopped ]]
    if [[ "$attachment" = allow ]]; then [[ "$status:$up" = running:success ]]; fi
    if [[ "$recovery" = reset ]]; then [[ "$retained" = delete ]]; fi
done < <(lifecycle_matrix_rows)
TEST_CASE='lifecycle catalog'
pass

TEST_CASE='recovery equivalence is explicit and independently validated'
validate_lifecycle_recovery_contracts
[[ $(lifecycle_recovery_representative ssh-fifo) = ssh-mode ]]
[[ $(lifecycle_recovery_representative ssh-pin) = ssh-client-pair ]]
[[ $(lifecycle_recovery_representative missing-network) = missing-network ]]
(
    unset 'LIFECYCLE_RECOVERY_REPRESENTATIVES[ssh-mode]'
    if validate_lifecycle_recovery_contracts; then exit 1; fi
) > "$FIXTURE/recovery-error" 2>&1
grep -Fq 'Missing or indirect recovery representative' "$FIXTURE/recovery-error"
(
    LIFECYCLE_RECOVERY_REPRESENTATIVES[ssh-fifo]=absent
    LIFECYCLE_RECOVERY_REPRESENTATIVES[absent]=absent
    if validate_lifecycle_recovery_contracts; then exit 1; fi
) > "$FIXTURE/recovery-error" 2>&1
grep -Fq 'Non-equivalent recovery contract' "$FIXTURE/recovery-error"
(
    LIFECYCLE_RECOVERY_REPRESENTATIVES[not-a-fixture]=ssh-mode
    if validate_lifecycle_recovery_contracts; then exit 1; fi
) > "$FIXTURE/recovery-error" 2>&1
grep -Fq 'Missing or indirect recovery representative' "$FIXTURE/recovery-error"
pass
