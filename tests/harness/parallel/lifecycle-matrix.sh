#!/bin/bash
# Exercise the external fault mechanism with real filesystem mutations. A
# broken injector must fail portable CI rather than silently weaken runtime.
set -Eeuo pipefail
TEST_CASE=setup
trap 'printf "FAIL [%s] line %s: %s\n" "$TEST_CASE" "$LINENO" "$BASH_COMMAND" >&2' ERR
pass() { printf 'PASS: %s\n' "$TEST_CASE"; }
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
FIXTURE=$(mktemp -d)
trap 'rm -rf "$FIXTURE"' EXIT
mkdir -p "$FIXTURE/bin" "$FIXTURE/real" "$FIXTURE/state"
export XDG_STATE_HOME="$FIXTURE/state" LIFECYCLE_REAL_BIN="$FIXTURE/real"
export LIFECYCLE_EVENTS="$FIXTURE/events" LIFECYCLE_FAULT_AT=1
ln -s "$(command -v mkdir)" "$FIXTURE/real/mkdir"
ln -s "$ROOT/tests/lib/lifecycle-fault.sh" "$FIXTURE/bin/mkdir"
ln -s "$(command -v mktemp)" "$FIXTURE/real/mktemp"
ln -s "$ROOT/tests/lib/lifecycle-fault.sh" "$FIXTURE/bin/mktemp"
for mode in before after; do
    TEST_CASE="mkdir failure $mode mutation"
    export LIFECYCLE_FAULT_MODE="$mode"
    : > "$LIFECYCLE_EVENTS"
    result=0
    "$FIXTURE/bin/mkdir" "$XDG_STATE_HOME/space and ' quote" || result=$?
    [[ "$result" = 125 ]]
    if [[ "$mode" = before ]]; then
        [[ ! -d "$XDG_STATE_HOME/space and ' quote" ]]
    else
        [[ -d "$XDG_STATE_HOME/space and ' quote" ]]
    fi
    [[ $(wc -l < "$LIFECYCLE_EVENTS") -eq 1 ]]
    pass
done
# An unrelated path must never be intercepted, even with a selected fault.
: > "$LIFECYCLE_EVENTS"
TEST_CASE='unrelated paths pass through'
"$FIXTURE/bin/mkdir" "$FIXTURE/unrelated"
[[ -d "$FIXTURE/unrelated" && ! -s "$LIFECYCLE_EVENTS" ]]
pass

export LIFECYCLE_FAULT_MODE=barrier
TEST_CASE='mkdir barrier follows real mutation'
export LIFECYCLE_READY="$FIXTURE/ready" LIFECYCLE_RELEASE="$FIXTURE/release"
mkfifo "$LIFECYCLE_READY" "$LIFECYCLE_RELEASE"
exec {ready}<> "$LIFECYCLE_READY"
exec {release}<> "$LIFECYCLE_RELEASE"
"$FIXTURE/bin/mkdir" "$XDG_STATE_HOME/barrier" &
worker=$!
trap 'kill "$worker" 2>/dev/null || true; rm -rf "$FIXTURE"' EXIT
IFS= read -r -t 5 token <&"$ready"
[[ "$token" = ready && -d "$XDG_STATE_HOME/barrier" ]]
kill -0 "$worker" # The mutation has happened, but the wrapper is paused.
printf 'release\n' >&"$release"
result=0
wait "$worker" || result=$?
[[ "$result" = 125 ]]
trap 'rm -rf "$FIXTURE"' EXIT
exec {ready}>&-
exec {release}>&-
pass

TEST_CASE='staging allocation failure before creation'
export LIFECYCLE_FAULT_MODE=before
: > "$LIFECYCLE_EVENTS"
result=0
"$FIXTURE/bin/mktemp" -d "$XDG_STATE_HOME/.ssh-generation.XXXXXXXX" > "$FIXTURE/allocation" || result=$?
[[ "$result" = 125 && ! -s "$FIXTURE/allocation" ]]
if compgen -G "$XDG_STATE_HOME/.ssh-generation.*" >/dev/null; then echo "FAIL: $TEST_CASE" >&2; exit 1; fi
pass

TEST_CASE='staging allocation has its own interruption barrier'
export LIFECYCLE_FAULT_MODE=barrier
: > "$LIFECYCLE_EVENTS"
exec {ready}<> "$LIFECYCLE_READY"
exec {release}<> "$LIFECYCLE_RELEASE"
"$FIXTURE/bin/mktemp" -d "$XDG_STATE_HOME/.ssh-generation.XXXXXXXX" > "$FIXTURE/allocation" &
worker=$!
trap 'kill "$worker" 2>/dev/null || true; rm -rf "$FIXTURE"' EXIT
IFS= read -r -t 5 token <&"$ready"
allocated=$(cat "$FIXTURE/allocation")
[[ "$token" = ready && -d "$allocated" && ! -e "$allocated/server" ]]
printf 'release\n' >&"$release"
result=0
wait "$worker" || result=$?
[[ "$result" = 125 ]]
trap 'rm -rf "$FIXTURE"' EXIT
exec {ready}>&-
exec {release}>&-
pass

TEST_CASE='failed removal is logged without reaching the engine'
unset LIFECYCLE_FAULT_MODE LIFECYCLE_FAULT_AT
export LIFECYCLE_BACKEND_LOG="$FIXTURE/backend"
cp "$ROOT/tests/fixtures/lifecycle-matrix/podman.sh" "$FIXTURE/real/podman"
chmod 755 "$FIXTURE/real/podman"
ln -s "$ROOT/tests/lib/lifecycle-fault.sh" "$FIXTURE/bin/podman"
: > "$LIFECYCLE_EVENTS"
: > "$LIFECYCLE_BACKEND_LOG"
export LIFECYCLE_FAIL_REMOVE=true
result=0
"$FIXTURE/bin/podman" rm -f fixture-dev || result=$?
[[ "$result" = 125 && ! -s "$LIFECYCLE_BACKEND_LOG" ]]
grep -Fxq 'podman rm -f fixture-dev' "$LIFECYCLE_EVENTS"
unset LIFECYCLE_FAIL_REMOVE
pass

TEST_CASE='retention inspection failure leaves existence and other reads working'
export LIFECYCLE_FAIL_HOME_INSPECT=fixture-home
: > "$LIFECYCLE_EVENTS"
result=0
"$FIXTURE/bin/podman" volume inspect fixture-home --format 'jailbox.ephemeral-home' || result=$?
[[ "$result" = 125 && ! -s "$LIFECYCLE_BACKEND_LOG" && ! -s "$LIFECYCLE_EVENTS" ]]
"$FIXTURE/bin/podman" volume exists fixture-home
"$FIXTURE/bin/podman" volume inspect fixture-home --format '{{.Mountpoint}}'
"$FIXTURE/bin/podman" volume inspect different-home --format 'jailbox.ephemeral-home'
[[ $(wc -l < "$LIFECYCLE_BACKEND_LOG") -eq 3 ]]
unset LIFECYCLE_FAIL_HOME_INSPECT
pass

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
    network_event='podman network create --internal --subnet 10.240.200.0/24 fixture-net-internal'
    write_event='jailbox-core dev store-ssh-port /state 61357'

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
# Paths, hashes and allocation suffixes are irrelevant to operation membership.
cp "$ROOT/tests/fixtures/lifecycle-matrix/up.trace" "$FIXTURE/up-trace"
cp "$ROOT/tests/fixtures/lifecycle-matrix/cleanup.trace" "$FIXTURE/cleanup-trace"
for scenario in up:false up:none up:new-ephemeral up:resume up:plain-network up:home-setup \
    up:git-relay-new up:git-relay-existing up:git-relay-repair up:git-relay-resume stop:false stop:true reset:false --clean:false --clean:true --clean:git-relay; do
    command=${scenario%:*}; policy=${scenario#*:}
    if [[ "$policy" = git-relay-new || "$policy" = git-relay-existing || "$policy" = git-relay-repair ]]; then
        : > "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'mkdir -m 700 -- /state/git-relay' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'jailbox-core dev git-clone /state/git-relay /usr/bin/git /project' >> "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'git --no-replace-objects clone --no-local /project /state/git-relay/.gitrelay-123' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'jailbox-core dev git-prepare /state/git-relay /usr/bin/git /project' \
            'jailbox-core dev path-policy-file /state/ssh-generation/path-policy hold digest commit' >> "$FIXTURE/coverage"
        if [[ "$policy" != git-relay-existing ]]; then
            printf '%s\n' 'git remote add jailbox jailbox::0123456789ab' >> "$FIXTURE/coverage"
        fi
        printf '%s\n' 'podman run --name fixture --cidfile /state/container-id' >> "$FIXTURE/coverage"
        if [[ "$policy" = git-relay-new ]]; then
            printf '%s\n' 'jailbox-core dev publish /project /state/forwarding /usr/bin/git' \
                'jailbox-core dev start /state/forwarding abc /ssh fixture' >> "$FIXTURE/coverage"
        fi
        # The remote command is one SSH argument, escaped by the trace's %q.
        remote_event='ssh -F /ssh fixture /usr/local/lib/jailbox/jailbox-container\ dev\ git-config'
        printf '%s\n' "$remote_event" >> "$FIXTURE/coverage"
        lifecycle_fault_event_applies "$command" "$policy" "$remote_event"
    elif [[ "$policy" = git-relay-resume ]]; then
        printf '%s\n' 'jailbox-core dev retire /state/forwarding' 'jailbox-core dev git-quiesce /state/git-relay' \
            'jailbox-core dev publish /project /state/forwarding /usr/bin/git' \
            'podman start jailbox-project-abc' 'jailbox-core dev start /state/forwarding abc /ssh fixture' > "$FIXTURE/coverage"
    elif [[ "$policy" = git-relay ]]; then
        printf '%s\n' 'jailbox-core dev git-clean /state/git-relay --retire-launch' \
            'rm -rf -- /state/jailbox/projects/abc' > "$FIXTURE/coverage"
    elif [[ "$policy" = resume ]]; then
        printf '%s\n' 'podman start jailbox-project-abc-proxy' 'podman start jailbox-project-abc' > "$FIXTURE/coverage"
    elif [[ "$policy" = plain-network ]]; then
        printf '%s\n' 'podman network create --label digest=abc jailbox-project-abc-net' > "$FIXTURE/coverage"
    elif [[ "$policy" = home-setup ]]; then
        printf '%s\n' 'ssh -F /ssh -T jailbox-project-abc /usr/local/lib/jailbox/jailbox-container\ dev\ exec\ /home/jailbox/project\ Zml4dHVyZQA=' \
            'mv -f -- /state/.home-setup-complete.temp /state/home-setup-complete' > "$FIXTURE/coverage"
    elif [[ "$policy" = new-ephemeral ]]; then
        grep -E -- '--cidfile|^ssh ' "$FIXTURE/up-trace" > "$FIXTURE/coverage"
        LIFECYCLE_EVENTS="$FIXTURE/coverage" "$FIXTURE/bin/podman" volume create \
            --label policy --opt o=uid=0,gid=0 home
    elif [[ "$command" = reset ]]; then
        printf '%s\n' 'podman volume rm jailbox-project-abc-home' 'rm -rf -- /state/home-setup-complete' \
            'rm -rf -- /state/ssh-generation /state/key' > "$FIXTURE/coverage"
    elif [[ "$policy" = true ]]; then
        printf '%s\n' 'podman volume rm jailbox-project-abc-home' > "$FIXTURE/coverage"
        if [[ "$command" = stop ]]; then
            printf '%s\n' 'rm -rf -- /state/ssh-generation /state/key' >> "$FIXTURE/coverage"
        fi
    elif [[ "$command" = up ]]; then
        cp "$FIXTURE/up-trace" "$FIXTURE/coverage"
        if [[ "$policy" != false ]]; then
            LIFECYCLE_EVENTS="$FIXTURE/coverage" "$FIXTURE/bin/podman" volume create \
                --label policy --opt o=uid=0,gid=0 home
        fi
    else
        cp "$FIXTURE/cleanup-trace" "$FIXTURE/coverage"
        if [[ "$command" = --clean ]]; then
            printf '%s\n' 'podman volume rm jailbox-project-abc-home' >> "$FIXTURE/coverage"
            printf '%s\n' 'podman image rm jailbox-project-abc-image' 'podman image rm jailbox-project-abc-proxy' \
                'rm -rf -- /state/jailbox/projects/abc' >> "$FIXTURE/coverage"
        else
            printf '%s\n' 'rm -rf -- /state/ssh-generation /state/key' >> "$FIXTURE/coverage"
        fi
    fi
    lifecycle_require_fault_coverage "$FIXTURE/coverage" "$command" "$policy"
    for ((point=1; point<=$(wc -l < "$FIXTURE/coverage"); point++)); do
        sed "${point}d" "$FIXTURE/coverage" > "$FIXTURE/reduced"
        # Preserve the total with an unrelated mutation: counts alone cannot pass.
        printf '%s\n' 'chmod 700 /unrelated' >> "$FIXTURE/reduced"
        if lifecycle_require_fault_coverage "$FIXTURE/reduced" "$command" "$policy" > "$FIXTURE/coverage-error" 2>&1; then
            printf 'FAIL: accepted missing %s operation %s\n' "$scenario" "$point" >&2; exit 1
        fi
        grep -q 'Missing fault coverage' "$FIXTURE/coverage-error"
    done
done
# Duplicating the proxy launch must not replace development-container coverage.
sed '/--cidfile/d' "$FIXTURE/up-trace" > "$FIXTURE/reduced"
printf '%s\n' 'podman run -d --name jailbox-project-abc-proxy --read-only' >> "$FIXTURE/reduced"
if lifecycle_require_fault_coverage "$FIXTURE/reduced" up false 2>/dev/null; then exit 1; fi
if lifecycle_require_fault_coverage "$FIXTURE/up-trace" up true 2>/dev/null; then exit 1; fi
cp "$FIXTURE/up-trace" "$FIXTURE/extended"
printf '%s\n' 'chmod 700 /additional-state' >> "$FIXTURE/extended"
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
    expect_success() { printf '%s\n' 'mkdir /some-state' > "$LIFECYCLE_EVENTS"; }
    matrix_die() { exit 42; }
    matrix_case_pass() { touch "$LOG/passed"; }
    run_mutation_faults up false
) > "$FIXTURE/guard-error" 2>&1 && result=0 || result=$?
[[ "$result" = 42 && ! -e "$FIXTURE/guard-log/passed" && ! -e "$FIXTURE/guard-log/expected-faults" ]]
grep -q 'Missing fault coverage' "$FIXTURE/guard-error"
pass

TEST_CASE='fault identities tolerate allocation suffixes but reject operation drift'
printf '%s\n' 'mkdir /state/.ssh-generation.ABC123/server' > "$FIXTURE/reference"
printf '%s\n' 'mkdir /state/.ssh-generation.DEF456/server' > "$FIXTURE/actual"
lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1
printf '%s\n' 'rm /state/.ssh-generation.DEF456/server' > "$FIXTURE/actual"
if lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1; then echo "FAIL: $TEST_CASE" >&2; exit 1; fi
printf '%s\n' 'mkdir /state/.ssh-generation.DEF456/other' > "$FIXTURE/actual"
if lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1; then echo "FAIL: $TEST_CASE" >&2; exit 1; fi
printf '%s\n' 'mv -f -- /state/.home-setup-complete.ABC123 /state/home-setup-complete' > "$FIXTURE/reference"
printf '%s\n' 'mv -f -- /state/.home-setup-complete.DEF456 /state/home-setup-complete' > "$FIXTURE/actual"
lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1
printf '%s\n' 'mv -f -- /state/.home-setup-complete.DEF456 /other/home-setup-complete' > "$FIXTURE/actual"
if lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1; then echo "FAIL: $TEST_CASE" >&2; exit 1; fi
pass

TEST_CASE='home creation identities tolerate only the fresh setup generation'
generation_a=$(printf '%064d' 1)
generation_b=$(printf '%064d' 2)
printf 'podman volume create --label jailbox.ephemeral-home=true --label jailbox.home-generation=%s --opt o=uid=0\\,gid=0 fixture-home\n' "$generation_a" > "$FIXTURE/reference"
sed "s/$generation_a/$generation_b/" "$FIXTURE/reference" > "$FIXTURE/actual"
lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1
for change in 's/ephemeral-home=true/ephemeral-home=false/' 's/fixture-home/other-home/' \
    's/home-generation=/other-label=/' "s/$generation_a/plain/" "s/$generation_a/${generation_b}0/"; do
    sed "$change" "$FIXTURE/reference" > "$FIXTURE/actual"
    if lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1; then exit 1; fi
done
pass

TEST_CASE='clone staging identities normalize only the allocation suffix'
printf '%s\n' 'git --no-replace-objects clone --no-local /project /state/git-relay/.gitrelay-123' > "$FIXTURE/reference"
printf '%s\n' 'git --no-replace-objects clone --no-local /project /state/git-relay/.gitrelay-789' > "$FIXTURE/actual"
lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1
printf '%s\n' 'git --no-replace-objects clone --no-local /other /state/git-relay/.gitrelay-789' > "$FIXTURE/actual"
if lifecycle_same_fault_event "$FIXTURE/reference" "$FIXTURE/actual" 1; then exit 1; fi
pass

TEST_CASE='native clone barrier pauses before publishing the destination'
ln -s "$(command -v git)" "$FIXTURE/real/git"
cp "$ROOT/tests/lib/lifecycle-fault.sh" "$FIXTURE/bin/git"
chmod 755 "$FIXTURE/bin/git"
export GIT_CONFIG_GLOBAL="$FIXTURE/gitconfig" GIT_CONFIG_NOSYSTEM=1
git init -q -b main "$FIXTURE/clone-source"
git -C "$FIXTURE/clone-source" -c user.name=Fixture -c user.email=fixture@example.invalid commit --allow-empty -qm seed
clone_events="$FIXTURE/clone-events"
clone_ready="$FIXTURE/clone-ready"
clone_release="$FIXTURE/clone-release"
mkfifo "$clone_ready" "$clone_release"
: > "$clone_events"
exec {ready}<> "$clone_ready"
exec {release}<> "$clone_release"
LIFECYCLE_EVENTS="$clone_events" LIFECYCLE_FAULT_AT=1 LIFECYCLE_FAULT_MODE=barrier \
    LIFECYCLE_READY="$clone_ready" LIFECYCLE_RELEASE="$clone_release" \
    "$FIXTURE/bin/git" --no-replace-objects clone --no-local "$FIXTURE/clone-source" "$XDG_STATE_HOME/.gitrelay-123" >/dev/null 2>&1 &
worker=$!
trap 'kill "$worker" 2>/dev/null || true; rm -rf "$FIXTURE"' EXIT
IFS= read -r -t 5 token <&"$ready"
[[ "$token" = ready && -d "$XDG_STATE_HOME/.gitrelay-123/.git" && ! -e "$XDG_STATE_HOME/clone" ]]
printf 'release\n' >&"$release"
result=0
wait "$worker" || result=$?
[[ "$result" = 125 ]]
trap 'rm -rf "$FIXTURE"' EXIT
exec {ready}>&-
exec {release}>&-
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
