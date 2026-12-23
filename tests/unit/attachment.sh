#!/bin/bash
# The complete attachment boundary against real credentials and a recorded
# engine/transport fixture. Production decisions do not define expectations.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/convergence-fixture.sh
source "$ROOT/tests/lib/convergence-fixture.sh"
# Load production handlers once; each observation still gets fresh shell state.
# The full policy matrix uses the shared attachment boundary via its record
# publisher. Public transport checks below prove each CLI caller gates sessions.
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"
attachment_records() (
    hash -r # Fixture tools may have been installed since the previous observation.
    # shellcheck disable=SC2030 # Each handler observation has isolated invocation state.
    PROJECT_DIR=$FIXTURE/project
    run_connection_info
)
export CONVERGENCE_SSH_LOG="$FIXTURE/ssh-calls"
ATTACH_PYTHON=$(command -v python3)
write_convergence_exec_helper
printf 'attachment\0input\377\n' > "$FIXTURE/exec-input"
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
observe() {
    local expected="$1" diagnostic="${2:-}" before result=0
    before=$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)
    : > "$CONVERGENCE_LOG"
    : > "$CONVERGENCE_SSH_LOG"
    if [[ ${ATTACH_PUBLIC:-false} = true ]]; then
        launch connection-info > "$FIXTURE/records" 2> "$FIXTURE/diagnostic" || result=$?
    else
        attachment_records > "$FIXTURE/records" 2> "$FIXTURE/diagnostic" || result=$?
    fi
    [[ "$before" = "$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)" && ! -s "$CONVERGENCE_LOG" ]] || fail 'attachment mutated resources, images, home, or credentials'
    if [[ "$expected" = allow ]]; then
        [[ "$result" = 0 ]] || { cat "$FIXTURE/diagnostic"; fail 'healthy attachment failed'; }
        printf 'ssh_config\t%s\0ssh_host\t%s\0remote_path\t%s\0project_id\t%s\0proxy_url\t%s\0git_relay\toff\0ephemeral_home\t%s\0' \
            "$GENERATION/ssh_config" "$PREFIX" /home/jailbox/project "$HASH" "$proxy" "${JAILBOX_CONFIG_EPHEMERAL_HOME:-false}" > "$FIXTURE/expected"
        cmp "$FIXTURE/expected" "$FIXTURE/records" || fail 'wrong connection bytes'
    else
        [[ "$result" != 0 && ! -s "$FIXTURE/records" ]] || fail 'refusal published connection records'
        grep -q "$diagnostic" "$FIXTURE/diagnostic" || { cat "$FIXTURE/diagnostic"; fail "missing diagnostic: $diagnostic"; }
    fi
    [[ ${ATTACH_PUBLIC:-false} = true ]] || return 0
    result=0
    CONVERGENCE_DRAIN_STDIN=true launch exec -- cat < "$FIXTURE/exec-input" > "$FIXTURE/exec-output" 2> "$FIXTURE/exec-diagnostic" || result=$?
    [[ "$before" = "$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)" && ! -s "$CONVERGENCE_LOG" ]] || fail 'exec mutated resources'
    if [[ "$expected" = allow ]]; then
        [[ "$result" = 0 ]] || fail 'exec attachment failed'
        cmp "$FIXTURE/exec-input" "$FIXTURE/exec-output" || fail 'exec attachment lost command input'
    else
        [[ "$result" != 0 && ! -s "$FIXTURE/exec-output" ]] || fail 'exec ran after attachment refusal'
        grep -q "$diagnostic" "$FIXTURE/exec-diagnostic" || fail 'exec lost refusal diagnostic'
    fi
    CONVERGENCE_DRAIN_STDIN=true "$ATTACH_PYTHON" "$ROOT/tests/lib/shell-terminal.py" \
        --cwd "$FIXTURE/project" --output "$FIXTURE/shell" --expect "$expected" -- "$ROOT/src/jailcore" shell || {
        cat "$FIXTURE/shell.stderr"; fail 'shell attachment decision failed';
    }
    [[ "$before" = "$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)" && ! -s "$CONVERGENCE_LOG" ]] || fail 'shell mutated resources'
    if [[ "$expected" = refuse ]]; then
        grep -q "$diagnostic" "$FIXTURE/shell.stderr" || fail 'shell lost refusal diagnostic'
    fi
}
check_foreign_network_member() {
    CONVERGENCE_FOREIGN_NETWORK="$1" observe refuse 'disconnect that container from this network before retrying'
    grep -Fq "network '$1' has unexpected container 'foreign-container'" "$FIXTURE/diagnostic" || fail 'foreign network member not identified'
    if grep -q 'jailbox stop\|jailbox --clean' "$FIXTURE/diagnostic"; then fail 'foreign network member recommends ineffective recovery'; fi
    [[ ! -s "$CONVERGENCE_SSH_LOG" ]] || fail 'transport preceded foreign member refusal'
}
mkdir -p "$XDG_STATE_HOME"
proxy=""
ATTACH_PUBLIC=true observe refuse 'jailcore up'
# A file launch adds protections that plain attachment cannot infer.
mkdir "$FIXTURE/project/private"
: > "$FIXTURE/project/jailbox.conf"
printf 'DEV_IMAGE=localhost/convergence\nHIDDEN_PATHS=private\n' > "$FIXTURE/project/custom.conf"
for attempt in first recreate; do
    frontend --config custom.conf --no-editor > "$FIXTURE/output"
    tr '\0' '\n' < "$CONVERGENCE_ENGINE/container.$PREFIX.argv" | grep -Fx 'mask=/home/jailbox/project/private' || fail "missing hidden mask on $attempt"
    ATTACH_PUBLIC=true observe refuse 'First check.*launch policy.*jailbox exec.*jailbox shell.*environment.*protections.*editor hosts.*jailbox stop.*original launch.*--config.*matching machine environment'
    launch stop
done
expect_success
ATTACH_PUBLIC=true observe allow
# Both an early compatibility failure and a late live-health failure must stop
# all three public consumers, with diagnostics and no success bytes/session.
ATTACH_PUBLIC=true CONVERGENCE_BAD_PROPERTY=ReadonlyRootfs observe refuse 'jailbox stop'
ATTACH_PUBLIC=true CONVERGENCE_SESSION_RESULT=hardening observe refuse 'jailbox stop'
check_foreign_network_member "$PREFIX-net"
before=$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)
: > "$CONVERGENCE_LOG"
if frontend --config jailbox.conf connection-info > "$FIXTURE/records" 2> "$FIXTURE/diagnostic"; then fail 'connection-info accepted --config'; fi
[[ ! -s "$FIXTURE/records" && ! -s "$CONVERGENCE_LOG" && "$before" = "$(snapshot; find "$FIXTURE/project" -type f -exec cksum {} + | LC_ALL=C sort)" ]] || fail '--config refusal published records or mutated state'
grep -q -- '--config cannot be used with connection-info' "$FIXTURE/diagnostic" || fail 'missing --config rejection diagnostic'
for property in UsernsMode ReadonlyRootfs EffectiveCaps SecurityOpt Privileged PortBindings Mounts legacy-identity .Config.Env '.Destination "/run/jailbox"'; do
    CONVERGENCE_BAD_PROPERTY="$property" observe refuse 'jailbox stop'
done
for result in identity authorized-keys sockets hardening proxy-env direct-route mount:0; do
    CONVERGENCE_SESSION_RESULT="$result" observe refuse 'jailbox stop'
done
CONVERGENCE_SSH_FAILURE=true observe refuse 'SSH validation command failed'
CONVERGENCE_MANAGED_SETTINGS_FAILURE=true observe refuse 'jailcore up'
reset_advice="Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone"
# Home policy precedence beats digest and SSH damage; inspection is not damage.
JAILBOX_CONFIG_EPHEMERAL_HOME=true observe refuse "First check.*EPHEMERAL_HOME=false.*$reset_advice.*ephemeral mode.*original launch"
CONVERGENCE_INSPECT_ERROR=volume observe refuse 'could not inspect'
chmod 644 "$GENERATION/key"
observe refuse 'SSH generation'
chmod 600 "$GENERATION/key"
launch stop >/dev/null
observe refuse 'jailcore up'
expect_success
# A stopped generation resumes, including recorded ephemeral homes.
echo exited > "$CONVERGENCE_ENGINE/container.$PREFIX.status"
observe refuse 'jailcore up'
expect_success
observe allow
# Every network role is checked, including one outside the requested mode.
printf '%064d\n' 0 > "$CONVERGENCE_ENGINE/network.$PREFIX-net-internal"
observe refuse 'configuration and jailbox version'
launch stop >/dev/null
export JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com
proxy=http://10.240.57.2:8888
expect_success
ATTACH_PUBLIC=true observe allow
check_foreign_network_member "$PREFIX-net-internal"
check_foreign_network_member "$PREFIX-net-external"
CONVERGENCE_UPSTREAM_FAILURE=true observe allow
if grep -q '^readiness upstream ' "$CONVERGENCE_SSH_LOG"; then fail 'attachment contacted the advisory upstream website'; fi
CONVERGENCE_PROXY_FAILURE=true observe refuse 'proxy'
ATTACH_PUBLIC=true CONVERGENCE_DENIAL_TRANSPORT_FAILURE=true observe refuse 'transport failed'
CONVERGENCE_DENIAL_CODE=200 observe refuse 'outside the allowlist'
CONVERGENCE_MANAGED_SETTINGS_FAILURE=true observe refuse 'jailcore up'
# A missing required proxy is resumable through up.
rm "$CONVERGENCE_ENGINE/container.$PREFIX-proxy"
observe refuse 'jailcore up'
launch stop >/dev/null
unset JAILBOX_CONFIG_EGRESS_ALLOW_0 JAILBOX_CONFIG_DEV_IMAGE
proxy=""
export JAILBOX_CONFIG_READONLY_PATHS=
# Both explicit and implicit vanished Containerfiles use attachment digest
# classification and refuse before any SSH or build, never launch discovery.
for selection in implicit explicit; do
    printf 'FROM debian\n' > "$FIXTURE/project/Containerfile"
    if [[ "$selection" = explicit ]]; then export JAILBOX_CONFIG_DEV_CONTAINERFILE=Containerfile; fi
    expect_success
    rm "$FIXTURE/project/Containerfile"
    CONVERGENCE_SSH_FAILURE=true observe refuse 'configuration and jailbox version'
    [[ ! -s "$CONVERGENCE_SSH_LOG" ]] || fail "transport ran before digest refusal"
    if grep -q 'no Containerfile found\|configured Containerfile does not exist' "$FIXTURE/diagnostic"; then fail 'attachment used launch selector'; fi
    launch stop >/dev/null
    unset JAILBOX_CONFIG_DEV_CONTAINERFILE
done
export JAILBOX_CONFIG_DEV_IMAGE=localhost/convergence JAILBOX_CONFIG_DEV_CONTAINERFILE=missing
ln -s nowhere "$FIXTURE/project/Containerfile"
expect_success
observe allow
printf 'PASS: attachment schema, complete preflight, recovery, and non-mutation\n'

# Missing transport prerequisites are reported before engine discovery.
mkdir "$FIXTURE/no-keygen"
for tool in bash dirname basename realpath podman ssh; do
    ln -s "$(command -v "$tool")" "$FIXTURE/no-keygen/$tool"
done
: > "$CONVERGENCE_LOG"
if PATH="$FIXTURE/no-keygen" launch connection-info > "$FIXTURE/records" 2> "$FIXTURE/diagnostic"; then fail 'missing ssh-keygen accepted'; fi
grep -q 'required command not found: ssh-keygen' "$FIXTURE/diagnostic" || fail 'missing keygen not diagnosed'
[[ ! -s "$FIXTURE/records" && ! -s "$CONVERGENCE_LOG" ]]
# Invalid path bytes cannot become published metadata or generated SSH syntax.
for suffix in $'\t' $'\n'; do
    if XDG_STATE_HOME="$FIXTURE/$suffix" launch connection-info > "$FIXTURE/records" 2> "$FIXTURE/diagnostic"; then fail 'control character path accepted'; fi
    [[ ! -s "$FIXTURE/records" ]]
    grep -q 'ASCII control character' "$FIXTURE/diagnostic"
done
# Home retention diagnosis outranks simultaneous SSH and digest damage.
chmod 644 "$GENERATION/key"
JAILBOX_CONFIG_MEMORY_LIMIT=3g JAILBOX_CONFIG_EPHEMERAL_HOME=true observe refuse "First check.*EPHEMERAL_HOME=false.*$reset_advice.*ephemeral mode.*original launch"
printf 'corrupt\n' > "$CONVERGENCE_ENGINE/volume.$PREFIX-home"
JAILBOX_CONFIG_MEMORY_LIMIT=3g observe refuse "$reset_advice"
printf 'false\n' > "$CONVERGENCE_ENGINE/volume.$PREFIX-home"
chmod 600 "$GENERATION/key"
launch --clean >/dev/null
export JAILBOX_CONFIG_EPHEMERAL_HOME=true
expect_success
JAILBOX_CONFIG_MEMORY_LIMIT=3g ATTACH_PUBLIC=true observe refuse 'First check.*jailbox stop.*deletes the recorded ephemeral home.*jailcore up.*matching machine environment'
echo exited > "$CONVERGENCE_ENGINE/container.$PREFIX.status"
observe refuse 'jailcore up'
if grep -q 'jailbox stop' "$FIXTURE/diagnostic"; then fail 'compatible stopped ephemeral generation requires stop'; fi
expect_success
observe allow
CONVERGENCE_SESSION_RESULT=project-write observe refuse 'correct host project ownership and permissions'
if grep -q 'jailbox stop\|jailbox --clean' "$FIXTURE/diagnostic"; then fail 'host permission failure recommends destructive recovery'; fi
# Missing local payloads require installation repair, not sandbox replacement.
mkdir "$FIXTURE/missing-installation"
ln -s "$ROOT/src/libexec" "$FIXTURE/missing-installation/libexec"
if (
    SCRIPT_DIR="$FIXTURE/missing-installation"
    LAUNCH_CONVERGING=false
    PROJECT_PATH_POLICY_READY=true # Isolate the missing-payload diagnostic.
    EFFECTIVE_READONLY_PATHS=()
    EGRESS_ALLOW=()
    validate_development_session full
) > "$FIXTURE/records" 2> "$FIXTURE/diagnostic"; then fail 'missing payload accepted'; fi
[[ ! -s "$FIXTURE/records" ]] || fail 'missing payload published success'
grep -q 'repair the jailbox installation' "$FIXTURE/diagnostic" || fail 'missing installation repair guidance'
if grep -q 'jailbox stop\|jailbox --clean' "$FIXTURE/diagnostic"; then fail 'missing payload recommends destructive recovery'; fi
printf 'PASS: attachment prerequisites, path syntax, and home-aware recovery precedence\n'

# Neither a truncated receipt nor a missing proxy template permits attachment.
cp -p "$GENERATION/container-id" "$FIXTURE/saved-id"
printf 'incomplete' > "$GENERATION/container-id"
observe refuse 'invalid container identity'
cp -p "$FIXTURE/saved-id" "$GENERATION/container-id"
launch stop >/dev/null
export JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com
proxy=http://10.240.57.2:8888
expect_success
SCRIPT_DIR="$FIXTURE/missing-installation" observe refuse 'could not read or render.*repair the jailbox installation'
[[ ! -s "$CONVERGENCE_SSH_LOG" ]] || fail 'transport preceded proxy template validation'
if grep -Eq 'jailbox (stop|reset|--clean)' "$FIXTURE/diagnostic"; then
    fail 'missing proxy template recommends destructive recovery'
fi
printf 'PASS: invalid required inputs cannot publish plausible connection records\n'

observe allow
cp "$FIXTURE/records" "$FIXTURE/full-path-records"
mkdir "$FIXTURE/attach-only"
for tool in bash dirname basename realpath podman ssh ssh-keygen cat tr cut sed sort id stat wc tail cmp awk sha256sum shasum; do
    resolved=$(command -v "$tool") || continue
    ln -s "$resolved" "$FIXTURE/attach-only/$tool"
done
PATH="$FIXTURE/attach-only" launch connection-info > "$FIXTURE/records" 2> "$FIXTURE/diagnostic" || { cat "$FIXTURE/diagnostic"; fail 'attachment added a build or editor dependency'; }
cmp "$FIXTURE/full-path-records" "$FIXTURE/records"
printf 'PASS: healthy attachment needs no cksum, Base64, or editor\n'
PATH="$FIXTURE/attach-only" "$ATTACH_PYTHON" "$ROOT/tests/lib/shell-terminal.py" \
    --cwd "$FIXTURE/project" --output "$FIXTURE/shell-tools" -- "$ROOT/src/jailcore" shell || {
    cat "$FIXTURE/shell-tools.stderr"; fail 'shell added a build, encoding, or editor dependency';
}
for tool in base64 mktemp rm; do
    ln -s "$(command -v "$tool")" "$FIXTURE/attach-only/$tool"
done
PATH="$FIXTURE/attach-only" launch exec bash -c 'printf %s attached' > "$FIXTURE/exec-output" 2> "$FIXTURE/exec-diagnostic" || {
    cat "$FIXTURE/exec-diagnostic"; fail 'exec added a build or editor dependency'
}
[[ $(cat "$FIXTURE/exec-output") = attached ]] || fail 'exec without build tools lost output'
printf 'PASS: healthy exec needs no cksum or editor\n'

# Public transport consumers and healthy reuse share both writable policy forms.
unset JAILBOX_CONFIG_READONLY_PATHS
for lane in writable-directory writable-file; do
    launch stop >/dev/null
    mkdir -p "$FIXTURE/project/writable-directory/protected"
    printf original > "$FIXTURE/project/writable-file"
    chmod 755 "$FIXTURE/project/writable-directory" "$FIXTURE/project/writable-directory/protected"
    chmod 644 "$FIXTURE/project/writable-file"
    export JAILBOX_CONFIG_WRITABLE_PATHS_0="$lane"
    export JAILBOX_CONFIG_READONLY_PATHS_0=writable-directory/protected
    expect_success
    expect_success
    ATTACH_PUBLIC=true observe allow
    ATTACH_PUBLIC=true CONVERGENCE_BAD_PROPERTY='.Destination "/home/jailbox/project/'"$lane"'"' observe refuse 'jailbox stop'
    ATTACH_PUBLIC=true CONVERGENCE_SESSION_RESULT=lane-mount observe refuse 'jailbox stop'
    if [[ "$lane" = writable-directory ]]; then
        ln -s ../../writable-file "$FIXTURE/project/writable-directory/protected/link"
        ln -s missing "$FIXTURE/project/writable-directory/protected/broken"
        ln -s cycle "$FIXTURE/project/writable-directory/protected/cycle"
        ATTACH_PUBLIC=true observe allow
        rm "$FIXTURE/project/writable-directory/protected/link"
        ln -s ../.. "$FIXTURE/project/writable-directory/protected/link"
        ATTACH_PUBLIC=true observe allow
        expect_success
    fi
    unset JAILBOX_CONFIG_WRITABLE_PATHS_0
    ATTACH_PUBLIC=true observe refuse 'jailbox stop'
done
printf 'PASS: writable directory and file policies support reuse and every attachment consumer without mutations\n'

# Alternating exceptions and duplicates share the same attachment boundary.
launch stop >/dev/null
mkdir -p "$FIXTURE/project/writable-directory/protected/generated/policy/output"
chmod 755 "$FIXTURE/project/writable-directory/protected/generated" \
    "$FIXTURE/project/writable-directory/protected/generated/policy" \
    "$FIXTURE/project/writable-directory/protected/generated/policy/output"
export JAILBOX_CONFIG_READONLY_PATHS_1=writable-directory/protected/generated/policy
export JAILBOX_CONFIG_WRITABLE_PATHS_0=writable-directory/protected/generated
export JAILBOX_CONFIG_WRITABLE_PATHS_1=writable-directory/protected/generated/policy/output
export JAILBOX_CONFIG_WRITABLE_PATHS_2=writable-directory/protected/generated
expect_success
expect_success
ATTACH_PUBLIC=true observe allow
ATTACH_PUBLIC=true CONVERGENCE_BAD_PROPERTY='.Destination "/home/jailbox/project/writable-directory/protected/generated/policy"' observe refuse 'jailbox stop'
unset JAILBOX_CONFIG_WRITABLE_PATHS_2
ATTACH_PUBLIC=true observe refuse 'jailbox stop'
unset JAILBOX_CONFIG_WRITABLE_PATHS_0 JAILBOX_CONFIG_WRITABLE_PATHS_1 JAILBOX_CONFIG_READONLY_PATHS_1

# Native masks share healthy reuse, inventory refusal and all public transports.
unset JAILBOX_CONFIG_READONLY_PATHS_0
for hidden in writable-file writable-directory; do
    launch stop >/dev/null
    export JAILBOX_CONFIG_HIDDEN_PATHS_0="$hidden"
    expect_success
    expect_success
    ATTACH_PUBLIC=true observe allow
    ATTACH_PUBLIC=true CONVERGENCE_BAD_PROPERTY=CreateCommand observe refuse 'jailbox stop'
    ATTACH_PUBLIC=true CONVERGENCE_BAD_PROPERTY='{{range .Mounts}}{{if not' observe refuse 'jailbox stop'
    ATTACH_PUBLIC=true CONVERGENCE_SESSION_RESULT=hidden-mask observe refuse 'jailbox stop'
    unset JAILBOX_CONFIG_HIDDEN_PATHS_0
    ATTACH_PUBLIC=true observe refuse 'jailbox stop'
done
launch stop >/dev/null
export JAILBOX_CONFIG_HIDDEN_PATHS_0=writable-file
: > "$CONVERGENCE_LOG"
CONVERGENCE_REJECT_MASK=true expect_failure "jailbox stop"
[[ $(grep -c '^run .*--cidfile ' "$CONVERGENCE_LOG") = 1 ]] || fail 'mask failure retried creation'
[[ ! -f "$CONVERGENCE_ENGINE/container.$PREFIX" && ! -d "$GENERATION" ]] || fail 'mask failure leaked container or credentials'
[[ -d "$CONVERGENCE_ENGINE/home" ]] || fail 'mask failure removed persistent home'
expect_success
ATTACH_PUBLIC=true observe allow
printf 'PASS: native masks gate reuse and every transport; option failure never retries unmasked
'
