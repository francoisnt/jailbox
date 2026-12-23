#!/bin/bash
# Real public dispatch, child core processes, and shared attachment policy.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/convergence-fixture.sh
source "$ROOT/tests/lib/convergence-fixture.sh"
fail() { echo "FAIL: $*" >&2; exit 1; }
export HOME="$FIXTURE/home" FAKE_TRACE="$FIXTURE/editor-trace"
export JAILBOX_INOTIFY_MAX_USER_WATCHES_FILE="$FIXTURE/no-limit"
mkdir "$HOME"
for editor in code codium; do
    cp "$ROOT/tests/fixtures/editor-client/editor.sh" "$FIXTURE/bin/$editor"
    chmod 755 "$FIXTURE/bin/$editor"
done
for editor in code codium; do
    for name in "${!JAILBOX_CONFIG_EGRESS_ALLOW_@}"; do unset "$name"; done
    : > "$CONVERGENCE_LOG"
    printf 'DEV_IMAGE=localhost/convergence\nEDITOR=%s\nEGRESS_ALLOW=example.com\n' "$editor" > "$FIXTURE/project/jailbox.conf"
    # File validation and local init do not depend on the editor implementation;
    # exercise them once. Both editors retain bootstrap/policy integration below.
    if [[ "$editor" = code ]]; then
        # The public file validator must delegate to core with no runtime prerequisites.
        mkdir -p "$FIXTURE/local-bin"
        for tool in bash dirname readlink realpath sort tr env; do
            ln -sf "$(command -v "$tool")" "$FIXTURE/local-bin/$tool"
        done
        PATH="$FIXTURE/local-bin" frontend --config jailbox.conf validate
        [[ ! -s "$CONVERGENCE_LOG" ]]
        printf 'DEV_IMAGE=selected\nEDITOR=code\n' > "$FIXTURE/project/selected.conf"
        PATH="$FIXTURE/local-bin" frontend --config selected.conf validate
        printf 'DEV_IMAGE=selected\nREADONLY_PATHS=missing\n' > "$FIXTURE/project/selected.conf"
        if PATH="$FIXTURE/local-bin" frontend --config selected.conf validate; then fail 'selected file was ignored'; fi
        rm "$FIXTURE/project/selected.conf"
        # Byte rejection must happen before Bash can turn poisoned input into a
        # valid frontend or validation policy, on each public file-driven path.
        cp "$FIXTURE/project/jailbox.conf" "$FIXTURE/valid.conf"
        printf 'DEV_IMAGE=localhost/conver\0gence\n' > "$FIXTURE/project/jailbox.conf"
        for mode in editor headless validate; do
            args=()
            case $mode in headless) args=(--no-editor) ;; validate) args=(--config jailbox.conf validate) ;; esac
            : > "$FAKE_TRACE"
            if frontend "${args[@]}" > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'NUL input accepted'; fi
            grep -q 'NUL byte' "$FIXTURE/error"
            [[ ! -s "$CONVERGENCE_LOG" && ! -s "$FAKE_TRACE" ]]
        done
        cp "$FIXTURE/valid.conf" "$FIXTURE/project/jailbox.conf"
    fi
    # Inventory must run before any lifecycle call, including reopening.
    if FAKE_INVENTORY_STATUS=42 frontend > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'inventory failure accepted'; fi
    [[ ! -s "$CONVERGENCE_LOG" ]]
    : > "$FAKE_TRACE"
    JAILBOX_CONFIG_DEV_IMAGE=ignored-secret JAILBOX_EDITOR=invalid EDITOR=invalid frontend > "$FIXTURE/out" 2> "$FIXTURE/error"
    grep -q JAILBOX_CONFIG_DEV_IMAGE "$FIXTURE/error"
    if grep -q ignored-secret "$FIXTURE/error"; then fail 'ignored value leaked'; fi
    [[ $(cat "$FAKE_TRACE") = "inventory:$editor"$'\n'"launch:$editor" ]]
    # The equivalent machine policy reaches connection-info, exec, and shell.
    export JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf
    export JAILBOX_CONFIG_EGRESS_ALLOW_0=example.com
    if [[ $editor == code ]]; then
        hosts=(example.com update.code.visualstudio.com vscode.download.prss.microsoft.com main.vscode-cdn.net vo.msecnd.net)
    else
        hosts=(example.com github.com githubusercontent.com)
    fi
    for name in "${!JAILBOX_CONFIG_EGRESS_ALLOW_@}"; do unset "$name"; done
    for index in "${!hosts[@]}"; do export "JAILBOX_CONFIG_EGRESS_ALLOW_$index=${hosts[index]}"; done
    # Matching independently specified machine policy proves the digest includes
    # all bootstrap hosts; exact filter bytes prove rendering uses that same set.
    printf '%s\n' "${hosts[@]}" | LC_ALL=C sort -u | sed 's/\./\\./g' | awk '{print "^" $0 "$"; print "\\." $0 "$"}' > "$FIXTURE/filter.expected"
    cmp "$FIXTURE/filter.expected" "$XDG_STATE_HOME/jailbox/projects/$HASH/tinyproxy-filter"
    grep -Fq -- "$FIXTURE/project/jailbox.conf:/home/jailbox/project/jailbox.conf:Z,ro" "$CONVERGENCE_LOG"
    launch connection-info > "$FIXTURE/records"
    write_convergence_exec_helper
    # exec.sh owns exhaustive argv/stdin fidelity. Here the contract is that
    # file-derived bootstrap policy is accepted by each machine consumer.
    mode_file="$XDG_STATE_HOME/jailbox/launch-modes/$HASH"
    for stale in missing headless; do
        if [[ $stale = missing ]]; then rm "$mode_file"; else printf "%s\n" "$stale" > "$mode_file"; chmod 600 "$mode_file"; fi
        if frontend exec true > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail "attached with $stale editor mode"; fi
        grep -Fq "jailbox stop" "$FIXTURE/error"
    done
    status=0
    FAKE_EDITOR_STATUS=44 frontend > "$FIXTURE/out" 2> "$FIXTURE/error" || status=$?
    [[ $status == 44 && $(cat "$mode_file") == "$editor" ]]
    frontend exec printf '%s' attached > "$FIXTURE/actual"
    [[ $(cat "$FIXTURE/actual") = attached ]]
    python3 "$ROOT/tests/lib/shell-terminal.py" --cwd "$FIXTURE/project" --output "$FIXTURE/shell" -- "$CONVERGENCE_RUNTIME/libexec/jailbox" shell
    # Include editor hosts explicitly, reorder and repeat: both paths now agree.
    host_csv=
    for host in "${hosts[@]}"; do host_csv="$host${host_csv:+,$host_csv}"; done
    printf 'DEV_IMAGE=localhost/convergence\nEDITOR=%s\nEGRESS_ALLOW=%s,example.com\n' "$editor" "$host_csv" > "$FIXTURE/project/jailbox.conf"
    : > "$CONVERGENCE_LOG"
    for index in "${!hosts[@]}"; do
        export "JAILBOX_CONFIG_EGRESS_ALLOW_$index=${hosts[${#hosts[@]}-1-index]}"
    done
    export "JAILBOX_CONFIG_EGRESS_ALLOW_${#hosts[@]}=example.com"
    launch up > "$FIXTURE/out" 2> "$FIXTURE/error"
    frontend --no-editor > "$FIXTURE/out" 2> "$FIXTURE/error"
    frontend > "$FIXTURE/out" 2> "$FIXTURE/error"
    if grep -Eq '^(run|start|stop|rm|network create|volume create)' "$CONVERGENCE_LOG"; then fail 'equivalent policy recreated resources'; fi
    cmp "$FIXTURE/filter.expected" "$XDG_STATE_HOME/jailbox/projects/$HASH/tinyproxy-filter"
    before=$(snapshot)
    : > "$CONVERGENCE_LOG"
    export "JAILBOX_CONFIG_EGRESS_ALLOW_${#hosts[@]}=changed.example.com"
    for command in connection-info exec; do
        args=(); [[ "$command" != exec ]] || args=(true)
        if launch "$command" "${args[@]}" > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'changed policy attached'; fi
        grep -q 'jailbox stop' "$FIXTURE/error"
    done
    python3 "$ROOT/tests/lib/shell-terminal.py" --cwd "$FIXTURE/project" --output "$FIXTURE/shell" --expect refuse -- "$CONVERGENCE_RUNTIME/jailcore" shell
    assert_no_mutation
    # File change refuses before editor launch; the frontend never repairs state.
    printf 'DEV_IMAGE=localhost/convergence\nEDITOR=code\nEGRESS_ALLOW=changed.example.com\n' > "$FIXTURE/project/jailbox.conf"
    : > "$FAKE_TRACE"
    if frontend exec true > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail "changed file attached"; fi
    grep -q -- "--config" "$FIXTURE/error"
    python3 "$ROOT/tests/lib/shell-terminal.py" --cwd "$FIXTURE/project" --output "$FIXTURE/shell" --expect refuse -- "$CONVERGENCE_RUNTIME/libexec/jailbox" shell
    if frontend > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'changed file policy launched'; fi
    [[ $(cat "$FAKE_TRACE") = 'inventory:code' ]]
    assert_no_mutation
    if [[ "$editor" = code ]]; then
        # Init is local even with running/stopped containers, networks, or only a home.
        for state in running stopped networks home; do
            case $state in
                stopped) for resource in "$PREFIX" "$PREFIX-proxy"; do podman stop "$resource" >/dev/null; done ;;
                networks) for resource in "$PREFIX" "$PREFIX-proxy"; do podman rm -f "$resource" >/dev/null; done ;;
                home) frontend stop >/dev/null ;;
            esac
            before=$(snapshot)
            : > "$CONVERGENCE_LOG"
            rm "$FIXTURE/project/jailbox.conf"
            frontend init > "$FIXTURE/out"
            assert_no_mutation
        done
    fi
    launch --clean >/dev/null
    unset JAILBOX_CONFIG_PROTECTION_ANCHORS_0
done
printf 'PASS: public file validation, editor sequencing, equivalent reuse, and machine attachment\n'

# Config selection participates in both the digest gate and mount arguments.
for name in "${!JAILBOX_CONFIG_@}"; do unset "$name"; done
printf 'DEV_IMAGE=localhost/convergence\n' > "$FIXTURE/project/jailbox.conf"
cp "$FIXTURE/project/jailbox.conf" "$FIXTURE/project/selected.conf"
cp "$FIXTURE/project/jailbox.conf" "$FIXTURE/external.conf"
frontend --no-editor > "$FIXTURE/out"
before=$(snapshot)
: > "$CONVERGENCE_LOG"
if frontend --config selected.conf --no-editor > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'new anchor reused'; fi
grep -q 'jailbox stop' "$FIXTURE/error"
assert_no_mutation
frontend --config "$FIXTURE/external.conf" --no-editor > "$FIXTURE/out"
if grep -Eq '^(run|start|stop|rm|network create|volume create)' "$CONVERGENCE_LOG"; then fail 'external selection changed policy'; fi
frontend stop > "$FIXTURE/out"
: > "$CONVERGENCE_LOG"
frontend --config selected.conf --no-editor > "$FIXTURE/out"
for anchor in jailbox.conf selected.conf; do
    grep -Fq -- "$FIXTURE/project/$anchor:/home/jailbox/project/$anchor:Z,ro" "$CONVERGENCE_LOG"
done
export JAILBOX_CONFIG_DEV_IMAGE=localhost/convergence
export JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf JAILBOX_CONFIG_PROTECTION_ANCHORS_1=selected.conf
launch connection-info > "$FIXTURE/records"
unset JAILBOX_CONFIG_PROTECTION_ANCHORS_1
before=$(snapshot)
: > "$CONVERGENCE_LOG"
if launch connection-info > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'anchor absent from digest'; fi
assert_no_mutation
# Prelisting automatic anchors makes default and selected policies equivalent.
printf 'PROTECTION_ANCHORS=jailbox.conf,selected.conf\n' >> "$FIXTURE/project/jailbox.conf"
cp "$FIXTURE/project/jailbox.conf" "$FIXTURE/project/selected.conf"
frontend --no-editor > "$FIXTURE/out"
frontend --config selected.conf --no-editor > "$FIXTURE/out"
[[ "$before" == "$(snapshot)" ]]
if grep -Eq '^(run|start|stop|rm|network create|volume create)' "$CONVERGENCE_LOG"; then fail 'prelisted anchors recreated resources'; fi
: > "$CONVERGENCE_LOG"
# Explicit repetitions still participate in the digest.
sed 's/PROTECTION_ANCHORS=.*/PROTECTION_ANCHORS=jailbox.conf,selected.conf,jailbox.conf/' "$FIXTURE/project/jailbox.conf" > "$FIXTURE/repeated.conf"
cp "$FIXTURE/repeated.conf" "$FIXTURE/project/jailbox.conf"
if frontend --no-editor > "$FIXTURE/out" 2> "$FIXTURE/error"; then fail 'repeated anchor reused a different digest'; fi
grep -q 'jailbox stop' "$FIXTURE/error"
assert_no_mutation
frontend stop > "$FIXTURE/out"
frontend --no-editor > "$FIXTURE/out"
export JAILBOX_CONFIG_PROTECTION_ANCHORS_1=selected.conf JAILBOX_CONFIG_PROTECTION_ANCHORS_2=jailbox.conf
launch connection-info > "$FIXTURE/records"
printf 'PASS: config anchors affect digest and mounts; repetitions require explicit recovery\n'

# The frontend has already sent its approval when core checks its host tools.
# Switch the workspace at that boundary without changing the approved policy.
export REAL_REALPATH
REAL_REALPATH=$(command -v realpath)
cat > "$FIXTURE/bin/realpath" <<'CHANGE'
#!/bin/bash
set -euo pipefail
if [[ $1 = -e && ${3:-} = / ]]; then
    case ${CHANGE_WORKSPACE:-} in
        hold) rmdir .git ;;
        off) mkdir .git ;;
    esac
fi
exec "$REAL_REALPATH" "$@"
CHANGE
chmod 755 "$FIXTURE/bin/realpath"
for mode in hold off; do
    launch --clean >/dev/null
    printf 'DEV_IMAGE=localhost/convergence\nGIT_RELAY=%s\n' "$mode" > "$FIXTURE/project/jailbox.conf"
    for phase in create reuse resume; do
        if [[ $phase = reuse ]]; then
            frontend --no-editor </dev/null >/dev/null
        elif [[ $phase = resume ]]; then
            podman stop "$PREFIX" >/dev/null
        fi
        if [[ $mode = hold ]]; then mkdir "$FIXTURE/project/.git"; fi
        : > "$CONVERGENCE_LOG"
        if CHANGE_WORKSPACE=$mode frontend --no-editor </dev/null > "$FIXTURE/out" 2>&1; then
            fail "unapproved workspace mounted on $phase with GIT_RELAY=$mode"
        fi
        grep -q 'host permission inputs changed' "$FIXTURE/out"
        if grep -Eq '^(run|start) ' "$CONVERGENCE_LOG"; then fail "started after workspace change on $phase"; fi
        if [[ $mode = off ]]; then rmdir "$FIXTURE/project/.git"; fi
    done
done
rm "$FIXTURE/bin/realpath"
launch --clean >/dev/null
# A single grant continues to cover changes to direct-mount path rules.
mkdir -p "$FIXTURE/project/.git" "$FIXTURE/project/lane/private/open"
printf 'WRITABLE_PATHS=lane\n' >> "$FIXTURE/project/jailbox.conf"
frontend --no-editor <<< yes >/dev/null
frontend stop >/dev/null
printf 'DEV_IMAGE=localhost/convergence\nGIT_RELAY=off\nWRITABLE_PATHS=lane,lane/private/open\nREADONLY_PATHS=lane/private\n' > "$FIXTURE/project/jailbox.conf"
: > "$CONVERGENCE_LOG"
frontend --no-editor </dev/null >/dev/null
grep -Fq '/home/jailbox/project/lane/private:Z,ro' "$CONVERGENCE_LOG"
grep -Fq '/home/jailbox/project/lane/private/open:Z,rw' "$CONVERGENCE_LOG"
grant="$XDG_STATE_HOME/jailbox/permissions/$HASH-mount"
cp "$grant" "$FIXTURE/grant"
launch reset
cmp "$grant" "$FIXTURE/grant"
launch --clean
cmp "$grant" "$FIXTURE/grant"
