#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
export CONVERGENCE_REAL_SLEEP
CONVERGENCE_REAL_SLEEP=$(command -v sleep)
# shellcheck source=tests/lib/public-cli.sh
source "$ROOT/tests/lib/public-cli.sh" "$CONVERGENCE_TEST_CORE"
CONVERGENCE_RUNTIME="$FIXTURE/runtime"

export SETUP_TEST_PROJECT="$FIXTURE/project" SETUP_TEST_ROOT="$FIXTURE"
export CONVERGENCE_EXEC_PROJECT="$SETUP_TEST_PROJECT"
state=${GENERATION%/*}
record=$state/home-setup-complete
volume="$CONVERGENCE_ENGINE/volume.$PREFIX-home"
generation="$CONVERGENCE_ENGINE/home-generation.$PREFIX-home"

write_scripts() {
    cat > "$SETUP_TEST_PROJECT/setup" <<'SETUP'
#!/bin/sh
set -eu
test "$#" = 0
test "$PWD" = "$SETUP_TEST_PROJECT"
printf 'setup\n' >> "$SETUP_TEST_ROOT/calls"
cat > "$SETUP_TEST_ROOT/received"
SETUP
    cat > "$SETUP_TEST_PROJECT/provider" <<'PROVIDER'
#!/bin/sh
set -eu
test "$#" = 0
test "$PWD" = "$SETUP_TEST_PROJECT"
printf 'provider\n' >> "$SETUP_TEST_ROOT/calls"
printf 'home-setup-test-payload\000\377\n\n'
PROVIDER
    chmod 755 "$SETUP_TEST_PROJECT/setup" "$SETUP_TEST_PROJECT/provider"
}

assert_not_ready() {
    if grep -q 'Sandbox is ready' "$FIXTURE/stdout"; then
        echo 'Failed launch reported a ready sandbox' >&2
        exit 1
    fi
}

expect_exit() {
    local expected=$1 diagnostic=$2 status=0
    shift 2
    launch "$@" > "$FIXTURE/stdout" 2> "$FIXTURE/stderr" || status=$?
    if [[ "$status" != "$expected" ]] || ! grep -Fq "$diagnostic" "$FIXTURE/stderr"; then
        cat "$FIXTURE/stdout" "$FIXTURE/stderr" >&2
        printf 'Expected exit %s and %s, got %s\n' "$expected" "$diagnostic" "$status" >&2
        exit 1
    fi
    assert_not_ready
}

assert_private_cleanup() {
    if compgen -G "$state/.setup-*" >/dev/null || compgen -G "$state/.home-setup-complete.*" >/dev/null; then
        printf 'Temporary setup files survived\n' >&2
        exit 1
    fi
}

write_scripts
export JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=provider
mkdir "$SETUP_TEST_PROJECT/scripts"
ln -s . "$SETUP_TEST_PROJECT/linked"
ln -s setup "$SETUP_TEST_PROJECT/link"
for key in HOME_SETUP_SCRIPT SETUP_INPUT_SCRIPT; do
    name=JAILBOX_CONFIG_$key
    for path in ../setup /setup link linked/setup scripts missing; do
        (export "$name=$path"; expect_exit 1 "$key" up)
    done
    chmod 644 "$SETUP_TEST_PROJECT/setup"
    (export "$name=setup"; expect_exit 1 'readable executable regular file' up)
    chmod 755 "$SETUP_TEST_PROJECT/setup"
done
JAILBOX_CONFIG_HIDDEN_PATHS_0=provider expect_exit 1 'conflicts with HIDDEN_PATHS' up
JAILBOX_CONFIG_HOME_SETUP_SCRIPT='' expect_exit 1 'SETUP_INPUT_SCRIPT requires HOME_SETUP_SCRIPT' up
[[ ! -e "$CONVERGENCE_LOG" && ! -e "$FIXTURE/calls" ]]

for path in setup provider; do
    CONVERGENCE_REPLACE_SETUP="$SETUP_TEST_PROJECT/$path" expect_exit 1 'setup input or recipient changed' up
    [[ ! -e "$FIXTURE/calls" && ! -e "$volume" ]]
    assert_private_cleanup
    write_scripts
done

export JAILBOX_CONFIG_EPHEMERAL_HOME=true
CONVERGENCE_SESSION_RESULT=hardening expect_exit 1 'live process hardening' up
[[ ! -e "$FIXTURE/calls" && ! -e "$volume" ]]
assert_private_cleanup
expect_success
[[ $(cat "$volume") = true ]]
[[ $(cat "$FIXTURE/calls") = $'provider\nsetup' ]]
printf 'home-setup-test-payload\000\377\n\n' > "$FIXTURE/expected"
cmp "$FIXTURE/expected" "$FIXTURE/received"
cmp "$generation" "$record"
for path in setup provider; do
    grep -Fq "/home/jailbox/project/$path:Z,ro,rprivate" "$CONVERGENCE_LOG"
done
if grep -RaFq 'home-setup-test-payload' "$CONVERGENCE_LOG" "$FIXTURE/output" "$CONVERGENCE_ENGINE" "$XDG_STATE_HOME"; then
    printf 'Provider bytes reached jailbox logs or metadata\n' >&2
    exit 1
fi
assert_private_cleanup
cp "$record" "$FIXTURE/first-record"
printf 'edit without a shebang\n' > "$SETUP_TEST_PROJECT/setup"
chmod 644 "$SETUP_TEST_PROJECT/setup"
mv "$SETUP_TEST_PROJECT/provider" "$SETUP_TEST_PROJECT/other-provider"
JAILBOX_CONFIG_EPHEMERAL_HOME=true expect_success
CONVERGENCE_VOLUME_INSPECTIONS="$FIXTURE/volume-inspections" launch connection-info > "$FIXTURE/connection"
[[ $(cat "$FIXTURE/volume-inspections") = "$PREFIX-home" ]]
launch exec true
JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=other-provider expect_exit 1 'jailbox stop' up
podman stop "$PREFIX"
expect_exit 1 'SETUP_INPUT_SCRIPT path does not exist' up
mv "$SETUP_TEST_PROJECT/other-provider" "$SETUP_TEST_PROJECT/provider"
expect_success
[[ $(cat "$FIXTURE/calls") = $'provider\nsetup' ]]
printf '%064d\n' 1 > "$record"
expect_exit 1 'pending or unverified setup' connection-info
rm "$record"
expect_exit 1 'pending or unverified setup' connection-info
JAILBOX_CONFIG_EPHEMERAL_HOME=false expect_exit 1 'pending or unverified setup' up
grep -Fq "run 'jailbox stop' to delete the recorded ephemeral home" "$FIXTURE/stderr"
if grep -Eq 'Keep EPHEMERAL_HOME|jailbox reset|--clean' "$FIXTURE/stderr"; then exit 1; fi
JAILBOX_CONFIG_HOME_SETUP_SCRIPT=missing launch stop
[[ ! -e "$volume" && ! -e "$record" ]]
write_scripts
unset JAILBOX_CONFIG_SETUP_INPUT_SCRIPT
expect_success
[[ ! -s "$FIXTURE/received" ]]
if cmp -s "$FIXTURE/first-record" "$record"; then
    printf 'Recreated home reused the original completion record\n' >&2
    exit 1
fi
if CONVERGENCE_FAIL_RECORD_REMOVAL=true launch stop; then
    printf 'Stop succeeded despite failure to remove completion record\n' >&2
    exit 1
fi
[[ ! -e "$volume" && -f "$record" ]]
launch stop
[[ ! -e "$record" ]]

# Machine reuse checks the digest composed by the frontend. Compare both
# reports to the volume's stored retention with and without setup.
unset JAILBOX_CONFIG_EPHEMERAL_HOME JAILBOX_CONFIG_HOME_SETUP_SCRIPT
export JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf
printf 'yes\n' > "$FIXTURE/consent"
for setup in false true; do
    if [[ "$setup" = true ]]; then
        export JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=provider
    fi
    for retention in true omitted false; do
        config="$SETUP_TEST_PROJECT/jailbox.conf"
        printf 'DEV_IMAGE=localhost/convergence\n' > "$config"
        if [[ "$setup" = true ]]; then
            printf 'HOME_SETUP_SCRIPT=setup\nSETUP_INPUT_SCRIPT=provider\n' >> "$config"
        fi
        unset JAILBOX_CONFIG_EPHEMERAL_HOME
        if [[ "$retention" != omitted ]]; then
            printf 'EPHEMERAL_HOME=%s\n' "$retention" >> "$config"
            export JAILBOX_CONFIG_EPHEMERAL_HOME="$retention"
        fi
        : > "$CONVERGENCE_LOG"
        frontend --no-editor < "$FIXTURE/consent" > "$FIXTURE/summary"
        if [[ "$setup" = true ]]; then
            : > "$FIXTURE/consent"
            for path in setup provider; do
                grep -Fq "/home/jailbox/project/$path:Z,ro,rprivate" "$CONVERGENCE_LOG"
            done
        fi
        expected=false
        if [[ "$retention" = true ]]; then
            expected=true
            grep -Fxq 'Home is ephemeral and deleted on stop.' "$FIXTURE/summary"
        else
            grep -Fxq 'Home is persistent and kept on stop.' "$FIXTURE/summary"
        fi
        [[ $(cat "$volume") = "$expected" ]]
        expect_success
        launch connection-info > "$FIXTURE/connection"
        tr '\0' '\n' < "$FIXTURE/connection" | grep -Fxq "ephemeral_home"$'\t'"$expected"
        digest=$(cat "$CONVERGENCE_ENGINE/container.$PREFIX")
        case "$retention" in
            true) ephemeral_digest=$digest ;;
            omitted) persistent_digest=$digest; [[ "$digest" != "$ephemeral_digest" ]] ;;
            false) [[ "$digest" = "$persistent_digest" ]] ;;
        esac
        launch stop
        if [[ "$expected" = true ]]; then [[ ! -e "$volume" ]]; else [[ -f "$volume" ]]; fi
    done
    if [[ "$setup" = false ]]; then
        # Adding setup to a retained plain home runs neither script.
        before=$(cat "$FIXTURE/calls")
        unset JAILBOX_CONFIG_EPHEMERAL_HOME
        JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=provider expect_success
        [[ $(cat "$FIXTURE/calls") = "$before" && ! -e "$record" ]]
        launch reset
    fi
done
unset JAILBOX_CONFIG_EPHEMERAL_HOME JAILBOX_CONFIG_PROTECTION_ANCHORS_0 JAILBOX_CONFIG_SETUP_INPUT_SCRIPT
[[ -f "$volume" && -f "$record" ]]
before=$(cat "$FIXTURE/calls")
JAILBOX_CONFIG_EPHEMERAL_HOME=true expect_exit 1 'Set EPHEMERAL_HOME=false' up
expect_success
[[ $(cat "$FIXTURE/calls") = "$before" ]]
grant="$XDG_STATE_HOME/jailbox/permissions/$HASH-setup"
cp "$grant" "$FIXTURE/grant"
cp "$state/ssh-port" "$FIXTURE/port"
printf 'malformed\n' > "$SETUP_TEST_PROJECT/jailbox.conf"
before=$(snapshot)
: > "$CONVERGENCE_LOG"
CONVERGENCE_INSPECT_ERROR=volume expect_exit 1 'could not inspect retention' reset
if grep -Eq 'corrupt|jailbox (reset|stop|--clean)' "$FIXTURE/stderr"; then exit 1; fi
assert_no_mutation
CONVERGENCE_FAIL_REMOVE="$PREFIX" expect_exit 1 'could not remove container' reset
[[ -f "$volume" && -f "$record" && -f "$GENERATION/key" ]]
JAILBOX_CONFIG_EPHEMERAL_HOME=bad JAILBOX_CONFIG_HOME_SETUP_SCRIPT=missing launch reset </dev/null 2> "$FIXTURE/warning"
grep -Fq 'permanently deletes all home contents but preserves the sandbox Git clone' "$FIXTURE/warning"
rm "$SETUP_TEST_PROJECT/jailbox.conf"
launch reset
cmp "$grant" "$FIXTURE/grant"
cmp "$state/ssh-port" "$FIXTURE/port"
[[ ! -e "$volume" && ! -e "$record" && ! -e "$GENERATION" && $(launch status) = absent ]]
before=$(cat "$FIXTURE/calls")

# An unmarked persistent home predates setup support and is left alone.
printf 'false\n' > "$volume"
JAILBOX_CONFIG_EPHEMERAL_HOME=false expect_success
[[ $(cat "$FIXTURE/calls") = "$before" && ! -e "$record" ]]
launch --clean

# A failing provider never reaches the consumer. Rollback removes the fresh
# home so the user can fix the provider and relaunch without destructive clean.
write_scripts
printf '\nexit 42\n' >> "$SETUP_TEST_PROJECT/provider"
export JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=provider JAILBOX_CONFIG_EPHEMERAL_HOME=false
# Hold the real launch in rollback after a provider failure. A second
# signal must neither skip removal nor replace the original provider status.
fifo=$FIXTURE/rollback
mkfifo "$fifo" "$fifo.ready"
exec {ready}<>"$fifo.ready" {release}<>"$fifo"
provider_launch=${EPOCHREALTIME:-$SECONDS}
(cd "$SETUP_TEST_PROJECT" && CONVERGENCE_ROLLBACK_FIFO="$fifo" exec "$CONVERGENCE_RUNTIME/jailcore" up) > "$FIXTURE/stdout" 2> "$FIXTURE/stderr" &
rollback_pid=$!
IFS= read -r -t 15 token <&"$ready"
[[ $token = ready ]]
rollback_ready=${EPOCHREALTIME:-$SECONDS}
for sig in HUP INT TERM; do kill -s "$sig" "$rollback_pid"; done
rollback_release=${EPOCHREALTIME:-$SECONDS}
printf 'release\n' >&"$release"
status=0
wait "$rollback_pid" || status=$?
printf 'provider failure|launch|%s|rollback ready|%s|release|%s|exit|%s\n' \
    "$provider_launch" "$rollback_ready" "$rollback_release" "${EPOCHREALTIME:-$SECONDS}"
exec {ready}>&- {release}>&-
[[ $status = 42 ]]
grep -Fq 'SETUP_INPUT_SCRIPT failed' "$FIXTURE/stderr"
assert_not_ready
if [[ $(tail -n 1 "$FIXTURE/calls") != provider || -e "$volume" || -e "$record" ]]; then
    cat "$FIXTURE/stderr" >&2
    printf 'Failed provider reached setup or left a new home or setup record behind.\n' >&2
    exit 1
fi
grep -Fq 'relaunch to create a new home' "$FIXTURE/stderr"
if grep -Fq 'jailbox stop' "$FIXTURE/stderr"; then exit 1; fi
assert_private_cleanup
[[ $(JAILBOX_CONFIG_HOME_SETUP_SCRIPT=missing launch status) = absent ]]
write_scripts
expect_success
launch stop
[[ -f "$volume" ]]
JAILBOX_CONFIG_HOME_SETUP_SCRIPT=missing launch --clean
write_scripts
printf '\nexit 43\n' >> "$SETUP_TEST_PROJECT/setup"
JAILBOX_CONFIG_EPHEMERAL_HOME=true CONVERGENCE_FAIL_REMOVE="$PREFIX" expect_exit 43 'HOME_SETUP_SCRIPT failed' up
grep -Fq "run 'jailbox stop' to delete the recorded ephemeral home" "$FIXTURE/stderr"
[[ -f "$volume" && -f "$GENERATION/key" ]]
launch stop
JAILBOX_CONFIG_EPHEMERAL_HOME=true expect_exit 43 'HOME_SETUP_SCRIPT failed' up
[[ ! -e "$volume" && ! -e "$record" ]]
grep -Fq 'relaunch to create a new home' "$FIXTURE/stderr"
assert_private_cleanup

write_scripts
SETUP_TEST_MV_FAILURE=before expect_exit 1 'The persistent home is retained' up
[[ $(grep -Fc 'The persistent home is retained' "$FIXTURE/stderr") = 1 ]]
[[ $(tail -n 1 "$FIXTURE/calls") = setup && -f "$volume" && ! -e "$record" ]]
assert_private_cleanup
reset_advice="Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone.*original launch.*--config.*matching machine environment"
grep -q "$reset_advice" "$FIXTURE/stderr"
for command in up connection-info; do
    JAILBOX_CONFIG_EPHEMERAL_HOME=true expect_exit 1 'pending or unverified setup' "$command"
    grep -q "$reset_advice" "$FIXTURE/stderr"
    if grep -Eq 'EPHEMERAL_HOME=false|--clean|jailbox stop' "$FIXTURE/stderr"; then exit 1; fi
done
launch reset
: > "$FIXTURE/calls"
JAILBOX_CONFIG_EPHEMERAL_HOME=true expect_success
[[ $(cat "$volume") = true && $(cat "$FIXTURE/calls") = $'provider\nsetup' ]]
cmp "$generation" "$record"
launch stop
[[ ! -e "$volume" && ! -e "$record" ]]

# An error reported after the rename still leaves a completed persistent home.
SETUP_TEST_MV_FAILURE=after expect_exit 1 'Repeat your original launch' up
cmp "$generation" "$record"
if grep -Eq 'jailbox (reset|stop|--clean)' "$FIXTURE/stderr"; then exit 1; fi
before=$(cat "$FIXTURE/calls")
retry_start=${EPOCHREALTIME:-$SECONDS}
expect_success
printf 'retained setup marker|retry|%s|exit|%s\n' "$retry_start" "${EPOCHREALTIME:-$SECONDS}"
[[ $(cat "$FIXTURE/calls") = "$before" ]]
launch reset

interrupt_launch_at() {
    local marker=$1 pid attempt
    (cd "$SETUP_TEST_PROJECT" && exec "$CONVERGENCE_RUNTIME/jailcore" up) > "$FIXTURE/stdout" 2> "$FIXTURE/stderr" &
    pid=$!
    for ((attempt=0; attempt<100; attempt++)); do
        [[ ! -s "$marker" ]] || break
        "$CONVERGENCE_REAL_SLEEP" 0.05
    done
    kill -TERM "$pid" 2>/dev/null || true
    if wait "$pid" || [[ ! -s "$marker" ]]; then
        cat "$FIXTURE/stdout" "$FIXTURE/stderr" >&2
        exit 1
    fi
    grep -Fq 'home setup was interrupted' "$FIXTURE/stderr"
}

write_scripts
cat >> "$SETUP_TEST_PROJECT/provider" <<'BLOCK'
(
    # Simulate a child command retaining the provider's stdout.
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if [ -f "$SETUP_TEST_ROOT/provider-release" ]; then
            : > "$SETUP_TEST_ROOT/provider-child-survived"
            exit 0
        fi
        "$CONVERGENCE_REAL_SLEEP" 0.2
    done
) &
printf 'provider diagnostic before interruption\n' >&2
printf '%s\n' "$$" > "$SETUP_TEST_ROOT/provider-started"
wait
BLOCK
interrupt_launch_at "$FIXTURE/provider-started"
grep -Fxq 'provider diagnostic before interruption' "$FIXTURE/stderr"
grep -Fq 'Fix the setup error, then relaunch' "$FIXTURE/stderr"
if grep -Fq 'Killed' "$FIXTURE/stderr"; then
    cat "$FIXTURE/stderr" >&2
    exit 1
fi
touch "$FIXTURE/provider-release"
"$CONVERGENCE_REAL_SLEEP" 0.4
[[ ! -e "$FIXTURE/provider-child-survived" && ! -e "$volume" && ! -e "$record" ]]
assert_private_cleanup

write_scripts
cat >> "$SETUP_TEST_PROJECT/setup" <<'BLOCK'
printf '%s\n' "$$" > "$SETUP_TEST_ROOT/setup-started"
exec "$CONVERGENCE_REAL_SLEEP" 30
BLOCK
interrupt_launch_at "$FIXTURE/setup-started"
if kill -0 "$(cat "$FIXTURE/setup-started")" 2>/dev/null; then
    printf 'Interrupted setup process survived\n' >&2
    exit 1
fi
[[ -f "$volume" && ! -e "$record" ]]
assert_private_cleanup
expect_exit 1 'pending or unverified setup' up
write_scripts
launch reset
expect_success
[[ $(cat "$volume") = false ]]
cmp "$generation" "$record"
launch --clean
[[ -f "$grant" ]]

printf 'PASS: home setup policy, input, retention and interrupted launch\n'
