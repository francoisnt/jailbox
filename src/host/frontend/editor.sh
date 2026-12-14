# shellcheck disable=SC2030,SC2031 # Cleanup reads locals in the owning subshell.
# Editor client. The caller loads file-policy.sh.
EDITOR_MODULE_DIR=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck source=src/host/frontend/connection.sh
source "$EDITOR_MODULE_DIR/connection.sh"
# shellcheck source=src/host/frontend/settings.sh
source "$EDITOR_MODULE_DIR/settings.sh"

EDITOR_NAME=""
EDITOR_BIN=""
EDITOR_EXTENSIONS_DIR=""
EDITOR_BOOTSTRAP_HOSTS=()

warn_low_inotify_watch_limit() {
    local limit recommended=524288

    # Advisory only: use the public connection to inspect the kernel actually
    # running the editor server, including when Podman runs inside a VM.
    [[ -n "${EDITOR_CONNECTION[ssh_config]-}" && -n "${EDITOR_CONNECTION[ssh_host]-}" ]] || return 0
    # Keepalives cannot stop a hung remote command on a responsive server.
    # If the deadline utility is unavailable, skip this optional diagnostic.
    command -v timeout >/dev/null 2>&1 || return 0
    limit=$(timeout --kill-after=1s 5s ssh -n -F "${EDITOR_CONNECTION[ssh_config]}" \
        -o BatchMode=yes -o ConnectTimeout=3 \
        -o ServerAliveInterval=3 -o ServerAliveCountMax=1 \
        "${EDITOR_CONNECTION[ssh_host]}" \
        'cat /proc/sys/fs/inotify/max_user_watches' 2>/dev/null) || return 0
    [[ "$limit" =~ ^[0-9]{1,10}$ ]] || return 0
    ((10#$limit < recommended)) || return 0

    echo "⚠️  fs.inotify.max_user_watches is $limit in the container; VSCodium/VS Code Remote SSH may be unable to watch workspace file changes." >&2
    echo "   On the Linux host running Podman (the Podman VM on macOS), set fs.inotify.max_user_watches=$recommended in /etc/sysctl.d/60-jailbox-inotify.conf and run sudo sysctl --system." >&2
}

editor_preflight() {
    local requested=${FRONTEND_VALUES[EDITOR]-} selection inventory extension line found=0
    local state_home=${XDG_STATE_HOME:-${HOME:-}/.local/state}
    local -a errors=()
    EDITOR_NAME=""
    EDITOR_BIN=""
    EDITOR_EXTENSIONS_DIR=""
    EDITOR_BOOTSTRAP_HOSTS=()
    if [[ -n "$requested" ]]; then
        selection="file EDITOR=$requested"
        case "$requested" in
            code|codium) EDITOR_NAME=$requested ;;
            *) printf 'Error: %s; resolved editor: none; expected code or codium\n' "$selection" >&2; return 1 ;;
        esac
        EDITOR_BIN=$(command -v "$EDITOR_NAME") || EDITOR_BIN=""
    else
        selection='automatic discovery (codium, then code)'
        for EDITOR_NAME in codium code; do
            EDITOR_BIN=$(command -v "$EDITOR_NAME") && break
        done
        if [[ -z "$EDITOR_BIN" ]]; then
            printf 'Error: %s; resolved editor: none; missing binaries: codium, code; Remote SSH inventory cannot be checked\n' "$selection" >&2
            return 1
        fi
    fi
    case "$EDITOR_NAME" in
        codium)
            extension=jeanp413.open-remote-ssh
            EDITOR_EXTENSIONS_DIR=${HOME:-}/.vscode-oss/extensions
            EDITOR_BOOTSTRAP_HOSTS=(github.com githubusercontent.com)
            ;;
        code)
            extension=ms-vscode-remote.remote-ssh
            EDITOR_EXTENSIONS_DIR=${HOME:-}/.vscode/extensions
            EDITOR_BOOTSTRAP_HOSTS=(update.code.visualstudio.com vscode.download.prss.microsoft.com main.vscode-cdn.net vo.msecnd.net)
            ;;
    esac
    if [[ "${HOME:-}" != /* ]] || ! valid_settings_text "${HOME:-}"; then
        errors+=('profile home must be an absolute, control-free UTF-8 path')
    fi
    if [[ "$state_home" != /* ]] || ! valid_settings_text "$state_home"; then
        errors+=('profile state home must be an absolute, control-free UTF-8 path')
    fi
    if [[ -z "$EDITOR_BIN" ]]; then
        errors+=("missing executable $EDITOR_NAME; cannot check required extension $extension")
    elif ! inventory=$("$EDITOR_BIN" --extensions-dir "$EDITOR_EXTENSIONS_DIR" --list-extensions); then
        errors+=("extension inventory failed; required extension $extension could not be verified")
    else
        while IFS= read -r line; do
            [[ "$line" != "$extension" ]] || found=1
        done <<< "$inventory"
        [[ "$found" == 1 ]] || errors+=("missing required extension $extension in $EDITOR_EXTENSIONS_DIR")
    fi
    if [[ -n "${errors[*]-}" ]]; then
        printf 'Error: %s; resolved editor: %s\n' "$selection" "${EDITOR_BIN:-$EDITOR_NAME (not found)}" >&2
        printf '  %s\n' "${errors[@]}" >&2
        return 1
    fi
}

launch_editor_remote() {
    local profile settings state_home=${XDG_STATE_HOME:-$HOME/.local/state}
    [[ -n "$EDITOR_BIN" && -n "${EDITOR_CONNECTION[project_id]-}" ]] || return 1
    if [[ "$HOME" != /* ]] || ! valid_settings_text "$HOME"; then
        printf 'Error: invalid editor profile home\n' >&2
        return 1
    fi
    [[ "$state_home" = /* ]] && valid_settings_text "$state_home" || return 1
    profile=$state_home/jailbox/editor-profiles/${EDITOR_CONNECTION[project_id]}
    settings=$profile/User/settings.json
    write_editor_settings "$settings" || { printf 'Error: could not publish editor settings\n' >&2; return 1; }
    "$EDITOR_BIN" --extensions-dir "$EDITOR_EXTENSIONS_DIR" --user-data-dir "$profile" \
        --remote "ssh-remote+${EDITOR_CONNECTION[ssh_host]}" "${EDITOR_CONNECTION[remote_path]}"
}

cleanup_connection_output() {
    local status=$?
    if [[ -n "$connection_file" ]] && ! rm -f -- "$connection_file"; then
        printf 'Error: could not clean temporary connection records: %s\n' "$connection_file" >&2
        [[ "$status" != 0 ]] || status=1
    fi
    exit "$status"
}

# The subshell owns staging and editor state without changing caller traps.
launch_file() (
    local mode=${4:-editor} permission_result expected_id="" checksum=""
    local executable=$1 project=$2 selected=${3:-} connection_file=""
    trap cleanup_connection_output EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'exit 129' HUP
    load_file_policy "$project" "$selected" || return $?
    if [[ "$mode" = editor ]]; then editor_preflight || return $?; fi
    compose_machine_environment "${EDITOR_BOOTSTRAP_HOSTS[@]}" || return $?
    if [[ -n "${FRONTEND_VALUES[SETUP_INPUT_SCRIPT]-}${FRONTEND_VALUES[HOST_COMMAND_POLICY]-}" ||
        "${FRONTEND_VALUES[GIT_RELAY]-}" = direct || "${FRONTEND_VALUES[GIT_RELAY_PROJECT_CONFIG]-}" = true ]]; then
        permission_result=$("$EDITOR_MODULE_DIR/../../libexec/jailbox-review" permissions \
            --project="$FRONTEND_PROJECT" --provider="${FRONTEND_VALUES[SETUP_INPUT_SCRIPT]-}" \
            --recipient="${FRONTEND_VALUES[HOME_SETUP_SCRIPT]-}" --policy="${FRONTEND_VALUES[HOST_COMMAND_POLICY]-}" \
            --relay="${FRONTEND_VALUES[GIT_RELAY]-hold}" --project-config="${FRONTEND_VALUES[GIT_RELAY_PROJECT_CONFIG]-false}" \
            --allow="${FRONTEND_VALUES[GIT_RELAY_ALLOW]-}") || return 1
        read -r expected_id checksum <<< "$permission_result" || return 1
        [[ "$expected_id" =~ ^[0-9a-f]{12}$ && "$checksum" =~ ^[0-9a-f]{64}$ ]] || return 1
        FRONTEND_ENVIRONMENT+=("_JAILBOX_LAUNCH_CHECK=$checksum")
    fi
    run_core_command "$executable" up || return $?
    connection_file=$(mktemp "${TMPDIR:-/tmp}/jailbox-connection.XXXXXX") || return 1
    run_core_command "$executable" connection-info > "$connection_file" || return $?
    parse_connection_records "$connection_file" || return $?
    rm -f -- "$connection_file" || return 1
    connection_file=""
    if [[ -n "$expected_id" && "$expected_id" != "${EDITOR_CONNECTION[project_id]}" ]]; then
        connection_error 'project identity changed during launch'
        return 1
    fi
    launch_summary || return 1
    [[ "$mode" = editor ]] || return 0
    warn_low_inotify_watch_limit
    launch_editor_remote || return $?
)

launch_summary() {
    local relay=${EDITOR_CONNECTION[git_relay]} entry
    case "$relay" in
        off)
            printf 'Workspace is a direct mount. Edits to writable files change the host checkout immediately. Git publication is outside the relay.\n'
            if [[ -n "${FRONTEND_VALUES[WRITABLE_PATHS]-}" ]]; then
                printf 'Host writes are limited to configured writable paths, subject to path protections.\n'
            fi
            ;;
        hold|direct)
            printf 'Workspace is an independent Git clone. Edits stay separate from host files.\n'
            if [[ "$relay" = hold ]]; then
                printf 'Git relay holds pushes for host publication.\n'
            else
                printf 'Direct Git pushes are allowed subject to publication checks. Extra permissions %s.\n' "${FRONTEND_VALUES[GIT_RELAY_ALLOW]:-none}"
            fi
            printf 'Git relay transfers use host networking outside sandbox filtering.\n'
            ;;
    esac
    if [[ -z "${EDITOR_CONNECTION[proxy_url]}" ]]; then
        printf 'Networking is unrestricted. Sandbox programs can send data to the internet.\n'
    else
        printf 'HTTP(S) is limited to'
        for entry in "${FRONTEND_ENVIRONMENT[@]}"; do
            [[ "$entry" != JAILBOX_CONFIG_EGRESS_ALLOW_*=* ]] || printf ' %s' "${entry#*=}"
        done
        printf '\n'
    fi
    local programs=false
    if [[ "$relay" != off ]]; then programs=${FRONTEND_VALUES[GIT_RELAY_PROJECT_CONFIG]-false}; fi
    printf 'Host execution — setup input %q, command policy %q, repository Git programs %s.\n' \
        "${FRONTEND_VALUES[SETUP_INPUT_SCRIPT]:-none}" "${FRONTEND_VALUES[HOST_COMMAND_POLICY]:-none}" "$programs"
    if [[ "${EDITOR_CONNECTION[ephemeral_home]}" = true ]]; then
        printf 'Home is ephemeral and deleted on stop.\n'
    else
        printf 'Home is persistent and kept on stop.\n'
    fi
}
