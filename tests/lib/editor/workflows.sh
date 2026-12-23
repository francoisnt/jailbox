#!/bin/bash
# Integrated editor assertions; core readiness belongs to public CLI children.
# Sourced by editor-smoke.sh, sharing its fixture and editor helpers.
# shellcheck source=tests/lib/shell-connection.sh
source "$JAILBOX_DIR/tests/lib/shell-connection.sh"

occupy_editor_subnet() {
    local project=$1 ctr=$2 hash offset subnet name status
    local names="$LOG_DIR/$ctr.network-names" subnets="$LOG_DIR/$ctr.subnets" errors="$LOG_DIR/$ctr.network-inspect-error"
    hash=$(jailbox_project_hash_for_path "$project") || return 1
    offset=$(jailbox_project_hash_port_offset "$hash") || return 1
    subnet="10.240.$((1 + offset % 200)).0/24"
    ledger_record network "$ctr-editor-collision" || return 1
    if podman network create --internal --subnet "$subnet" "$ctr-editor-collision" >/dev/null 2>&1; then return 0; fi
    # An existing exact subnet also establishes the fixture; an unrelated
    # create failure does not. Cleanup only owns the ledger-recorded name.
    podman network ls --format '{{.Name}}' > "$names" || return 1
    while IFS= read -r name; do
        if ! podman network inspect "$name" --format '{{range .Subnets}}{{println .Subnet}}{{end}}' > "$subnets" 2> "$errors"; then
            # Listing and inspecting are separate operations. Only confirmed
            # disappearance is harmless; engine and existing-network errors fail.
            if podman network exists "$name"; then
                cat "$errors" >&2
                return 1
            else
                status=$?
                if [[ $status != 1 ]]; then cat "$errors" >&2; return 1; fi
            fi
            continue
        fi
        if grep -Fxq "$subnet" "$subnets"; then return 0; fi
    done < "$names"
    return 1
}

editor_stage_machine_policy() {
    local stage=$1 name index editor
    for name in "${!JAILBOX_CONFIG_@}"; do unset "$name"; done
    export JAILBOX_CONFIG_DEV_IMAGE
    JAILBOX_CONFIG_DEV_IMAGE=$(stage_test_image "$stage") || return 1
    export JAILBOX_CONFIG_PROTECTION_ANCHORS_0=jailbox.conf
    if [[ $stage == debian ]]; then
        export JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh JAILBOX_CONFIG_EPHEMERAL_HOME=false
    elif [[ $stage == egress ]]; then
        local hosts=(api.ipify.org)
        editor=$(editor_name) || return 1
        if [[ $editor == codium ]]; then
            hosts+=(github.com githubusercontent.com)
        else
            hosts+=(update.code.visualstudio.com vscode.download.prss.microsoft.com main.vscode-cdn.net vo.msecnd.net)
        fi
        for index in "${!hosts[@]}"; do export "JAILBOX_CONFIG_EGRESS_ALLOW_$index=${hosts[index]}"; done
    fi
}

verify_editor_settings() (
    local project=$1 stage=$2 proxy profile hash offset
    editor_stage_machine_policy "$stage" || return 1
    proxy=$(shell_connection_proxy "$project" "$JAILBOX_DIR/src/jailcore" "$LOG_DIR/$stage.editor-connection") || return 1
    profile=$(jailbox_editor_user_data "$project") || return 1
    python3 "$JAILBOX_DIR/tests/lib/editor/check-settings.py" "$profile/User/settings.json" "$(jailbox_ssh_config "$project")" || return 1
    python3 "$JAILBOX_DIR/tests/lib/editor/check-settings.py" "$project/.jailbox-editor-settings.json" "$(jailbox_ssh_config "$project")" || return 1
    if [[ $stage == egress ]]; then
        grep -Fxq 'allowed_https=yes' "$project/$EXT_TASK_RESULT" || return 1
        hash=$(jailbox_project_hash_for_path "$project") || return 1
        offset=$(jailbox_project_hash_port_offset "$hash") || return 1
        [[ -n $proxy && $proxy != "http://10.240.$((1 + offset % 200)).2:8888" ]] || return 1
    fi
)

editor_public_launch() (
    local project=$1
    shift
    export JAILBOX_TEST_EDITOR_REAL JAILBOX_TEST_CLI="$JAILBOX_DIR/src/jailbox"
    JAILBOX_TEST_EDITOR_REAL=$(editor_bin) || return 1
    # Initial launch already seeded trust preferences; later policy variants
    # must not use that initial fixture's machine environment for seeding.
    export JAILBOX_TEST_SEED_SETTINGS=0
    cd "$project" || return 1
    PATH="$project/.vscode/test-editor-bin:$PATH" "$JAILBOX_DIR/src/jailbox" "$@"
)

editor_reopen() {
    local project=$1 stage=$2 ctr=$3 mode=$4 baseline run_id
    shift 4
    cleanup_editor_workspace "$project" "$ctr" || return 1
    baseline=$(snapshot_remote_editor_connections "$project" "$ctr") || return 1
    if [[ $mode == resume ]]; then podman stop "$ctr" >/dev/null || return 1; fi
    run_id="$(date +%s)-$RANDOM-$mode"
    printf '%s\n' "$run_id" > "$project/.jailbox-editor-run-id" || return 1
    rm -f "$project/$PROOF_FILE" "$project/$EXT_ACTIVATION_MARKER" "$project/$EXT_TASK_RESULT" "$project/.jailbox-editor-settings.json" || return 1
    editor_public_launch "$project" "$@" || return 1
    wait_for_remote_editor_ready "$project" "$ctr" "$EDITOR_TIMEOUT" "$baseline" || return 1
    wait_for_task_result "$project" || return 1
    validate_task_result "$project" "$run_id" || return 1
    validate_proof "$project" "$stage" "$run_id" || return 1
    pass "public frontend $mode opens a fresh working editor"
}

editor_policy_fixture() {
    printf 'DEV_IMAGE=%s\nEDITOR=%s\nEGRESS_ALLOW=%s\nPROTECTION_ANCHORS=%s\n' "$2" "$3" "$4" "$5" > "$1"
}

verify_editor_workflows() {
    local project=$1 stage=$2 ctr=$3 selected other hosts image
    image=$(stage_test_image "$stage") || return 1
    local settings
    settings="$(jailbox_editor_user_data "$project")/User/settings.json" || return 1
    printf '\n// developer comment\n' >> "$settings" || return 1
    editor_reopen "$project" "$stage" "$ctr" reopen || return 1
    editor_reopen "$project" "$stage" "$ctr" resume || return 1
    grep -Fxq '// developer comment' "$settings" || return 1
    python3 "$JAILBOX_DIR/tests/lib/editor/check-settings.py" "$project/.jailbox-editor-settings.json" "$(jailbox_ssh_config "$project")" || return 1
    [[ $stage == egress ]] || return 0
    cleanup_editor_workspace "$project" "$ctr" || return 1
    selected=$(editor_name) || return 1
    other=code; [[ $selected != code ]] || other=codium
    # CI installs one pinned editor per job. The alternate client records
    # selection/launch while this job's real client proves actual attachment.
    cp "$JAILBOX_DIR/tests/fixtures/editor-client/editor.sh" "$project/.vscode/test-editor-bin/$other" || return 1
    chmod 755 "$project/.vscode/test-editor-bin/$other" || return 1
    local -x FAKE_TRACE="$project/switch-trace"
    : > "$FAKE_TRACE"
    if editor_public_launch "$project" --no-editor > "$project/refusal" 2>&1; then return 1; fi
    grep -q 'jailbox stop' "$project/refusal" || return 1
    editor_policy_fixture "$project/jailbox.conf" "$image" "$other" api.ipify.org '' || return 1
    if editor_public_launch "$project" > "$project/refusal" 2>&1; then return 1; fi
    grep -q 'jailbox stop' "$project/refusal" || return 1
    if grep -q '^launch:' "$FAKE_TRACE"; then return 1; fi
    editor_policy_fixture "$project/jailbox.conf" "$image" "$selected" api.ipify.org '' || return 1
    cp "$project/jailbox.conf" "$project/selected.conf" || return 1
    if editor_public_launch "$project" --config selected.conf > "$project/refusal" 2>&1; then return 1; fi
    grep -q 'jailbox stop' "$project/refusal" || return 1
    pass 'changed editor, headless, and config-anchor policies refuse'

    # Explicit recovery creates a policy where each switch is equivalent.
    (cd "$project" && "$JAILBOX_DIR/src/jailbox" stop) || return 1
    hosts=githubusercontent.com,api.ipify.org,github.com,vo.msecnd.net,main.vscode-cdn.net,vscode.download.prss.microsoft.com,update.code.visualstudio.com,api.ipify.org
    editor_policy_fixture "$project/jailbox.conf" "$image" "$selected" "$hosts" jailbox.conf,selected.conf || return 1
    cp "$project/jailbox.conf" "$project/selected.conf" || return 1
    editor_public_launch "$project" --no-editor || return 1
    editor_policy_fixture "$project/jailbox.conf" "$image" "$other" "$hosts" jailbox.conf,selected.conf || return 1
    : > "$FAKE_TRACE"
    editor_public_launch "$project" || return 1
    grep -qx "launch:$other" "$FAKE_TRACE" || return 1
    # selected.conf still selects the real pinned editor. It must attach and
    # run its task on the sandbox just used by the other/headless workflows.
    editor_reopen "$project" "$stage" "$ctr" switch --config selected.conf || return 1
    grep -Fxq '// developer comment' "$settings" || return 1
    pass 'prelisted bootstrap hosts and anchors permit editor/headless/config switches'
}

# Use the bootstrapped Debian home and its already installed proof extension.
verify_editor_git_relay() (
    local project=$1 ctr=$2 run_id=$3 log="$LOG_DIR/debian.git-relay" key tip clone ssh_config
    cleanup_editor_workspace "$project" "$ctr" || return 1
    cd "$project" || return 1
    "$JAILBOX_DIR/src/jailbox" stop || return 1
    for key in "${!GIT_@}"; do unset "$key"; done
    mkdir "$log" || return 1
    export GIT_CONFIG_GLOBAL="$log/gitconfig" GIT_CONFIG_NOSYSTEM=1
    printf '[user]\n\tname = Editor Fixture\n\temail = fixture@example.invalid\n' > "$GIT_CONFIG_GLOBAL" || return 1
    printf 'GIT_RELAY=direct\nREADONLY_PATHS=editor-protected.txt\n' >> jailbox.conf || return 1
    printf 'direct\n' > .jailbox-editor-git-mode || return 1
    printf 'protected file\n' > editor-protected.txt || return 1
    chmod 644 editor-protected.txt || return 1
    git init -q -b main || return 1
    git add README.txt jailbox.conf setup-home.sh editor-protected.txt .vscode/tasks.json \
        .vscode/jailbox-validate.sh .jailbox-editor-run-id .jailbox-editor-git-mode || return 1
    git commit -qm editor-fixture || return 1
    tip=$(git rev-parse HEAD) || return 1
    for key in origin fork; do
        git init -q --bare -b main "$log/$key.git" || return 1
        git remote add "$key" "$log/$key.git" || return 1
        git push -q "$key" main || return 1
    done
    printf '#!/bin/sh\nexit 1\n' > "$log/fork.git/hooks/pre-receive" || return 1
    chmod 755 "$log/fork.git/hooks/pre-receive" || return 1
    # Approve direct pushes to the two fixture remotes for this launch.
    PATH="$JAILBOX_DIR/src:$PATH" editor_public_launch "$project" <<< yes || return 1
    wait_for_remote_editor_ready "$project" "$ctr" "$EDITOR_TIMEOUT" || return 1
    ssh_config=$(jailbox_ssh_config "$project") || return 1
    clone="$(dirname "$(dirname "$ssh_config")")/git-relay/clone"
    wait_for_editor_git_result "$clone" "$run_id" direct "$log/direct" || return 1
    [[ $(git rev-parse HEAD) = "$tip" && ! -e editor-work.txt ]] || return 1
    PATH="$JAILBOX_DIR/src:$PATH" git fetch -q jailbox || return 1
    tip=$(git --git-dir="$log/origin.git" rev-parse refs/heads/editor-work) || return 1
    [[ $(git --git-dir="$log/origin.git" show -s --format='%ae %ce' "$tip") = \
        'editor-sandbox@example.invalid editor-sandbox@example.invalid' ]] || return 1
    [[ $(git rev-parse refs/remotes/jailbox/editor-work) = "$tip" ]] || return 1
    cleanup_editor_workspace "$project" "$ctr" || return 1
    "$JAILBOX_DIR/src/jailbox" stop || return 1
    PATH="$JAILBOX_DIR/src:$PATH" git fetch -q jailbox || return 1
    [[ $(git rev-parse refs/remotes/jailbox/editor-work) = "$tip" ]] || return 1

    # The next editor activation exercises the same retained clone in hold.
    printf 'hold\n' > "$clone/.jailbox-editor-git-mode" || return 1
    rm -f "$clone/.jailbox-editor-git-result" || return 1
    # Keep launch configuration host-owned; the clone retains its prior copy.
    sed 's/^GIT_RELAY=direct$/GIT_RELAY=hold/' jailbox.conf > "$log/hold.conf" || return 1
    cat "$log/hold.conf" > jailbox.conf || return 1
    PATH="$JAILBOX_DIR/src:$PATH" editor_public_launch "$project" || return 1
    wait_for_remote_editor_ready "$project" "$ctr" "$EDITOR_TIMEOUT" || return 1
    wait_for_editor_git_result "$clone" "$run_id" hold "$log/hold" || return 1
    if git --git-dir="$log/origin.git" rev-parse -q --verify refs/heads/editor-held >/dev/null; then return 1; fi
    cleanup_editor_workspace "$project" "$ctr" || return 1
    "$JAILBOX_DIR/src/jailcore" --clean || return 1
)

wait_for_editor_git_result() {
    local clone=$1 run_id=$2 mode=$3 log=$4 deadline=$((SECONDS + EDITOR_TIMEOUT + 60))
    while (( SECONDS < deadline )); do
        if [[ -f "$clone/.jailbox-editor-git-result" ]]; then
            cp "$clone/.jailbox-editor-git-result" "$log" || return 1
            cat "$log"
            grep -Fxq "run_id=$run_id" "$log" && grep -Fxq "mode=$mode" "$log" &&
                grep -Fxq 'status=ok' "$log"
            return
        fi
        sleep 1
    done
    echo "Editor Git proof timed out ($mode)" >&2
    return 1
}
