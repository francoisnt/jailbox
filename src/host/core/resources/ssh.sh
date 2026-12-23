project_path_type() {
    local path

    path="$1"
    if [ -f "$path" ]; then
        printf 'file\n'
    elif [ -d "$path" ]; then
        printf 'directory\n'
    else
        printf 'special\n'
    fi
}

contains_control_character() {
    local value LC_ALL=C

    value="$1"
    [[ "$value" =~ [$'\x01'-$'\x1f'$'\x7f'] ]]
}

# SSH key/config generation and readiness waiting.

SSH_DIR=""
LOCAL_PORT=""
SSH_CONFIG=""
KNOWN_HOSTS=""
KEY_FILE=""
SSHD_RUNTIME_DIR=""
SSH_GENERATION_DIR=""

validation_ssh() {
    ssh -F "$SSH_CONFIG" -o ConnectTimeout=3 -o ServerAliveInterval=3 \
        -o ServerAliveCountMax=2 "$CONTAINER_NAME" "$@"
}

encode_ssh_command() {
    core_tool encode "$@"
}

exec_ssh_command() {
    # The frame has a shell-safe alphabet. Stdin is exclusively command data.
    local helper
    helper=$(container_helper_command) || return 1
    exec ssh -F "$SSH_CONFIG" -T "$CONTAINER_NAME" "$helper exec $REMOTE_PATH $1"
}

validate_development_session() {
    assert_project_path_policy_ready || return 1
    local mode="$1" path result proxy="" index project_rw=true kind required_readonly_count source
    local -a steps=()
    local -a paths=(/) writable=() hidden=() missing_setup_paths=()
    shift
    if [[ ${1:-} = proof ]]; then
        steps=("${@:1:4}")
        shift 4
    fi
    if [[ "$PROJECT_ROOT_WRITABLE" = false ]]; then
        paths+=("$REMOTE_PATH")
        project_rw=false
    fi
    for path in "${EFFECTIVE_WRITABLE_PATHS[@]}"; do
        writable+=("$REMOTE_PATH/$path")
    done
    for path in "${EFFECTIVE_READONLY_PATHS[@]}"; do
        # Without the relay a host rename can move a live project bind.
        if [[ "$mode" = full &&
            ( "$path" = "${HOME_SETUP_SCRIPT:-}" || "$path" = "${SETUP_INPUT_SCRIPT:-}" ) &&
            ! -e "$PROJECT_DIR/$path" && ! -L "$PROJECT_DIR/$path" ]]; then
            missing_setup_paths+=("$REMOTE_PATH/$path")
        else
            paths+=("$REMOTE_PATH/$path")
        fi
    done
    required_readonly_count=${#paths[@]}
    paths+=("${missing_setup_paths[@]}")
    if [[ -n "${EFFECTIVE_HIDDEN_PATHS[*]-}" ]]; then
        source=$(project_root_mount_source) || return 1
    fi
    for path in "${EFFECTIVE_HIDDEN_PATHS[@]}"; do
        kind=$(project_path_type "$source/$path") || return 1
        hidden+=("$kind" "$REMOTE_PATH/$path")
    done
    if [[ "$mode" != mounts && -n "${EGRESS_ALLOW[*]-}" ]]; then proxy=${NETWORK_STATE[proxy_url]}; fi
    local payload="$SCRIPT_DIR/container/checks/validate-session.sh"
    if [[ ! -f "$payload" || ! -r "$payload" ]]; then
        if [[ -n ${steps[*]-} ]]; then
            result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" "${steps[@]}") || return 1
            [[ "$result" = ok ]] || refuse_forwarding_attachment
        fi
        refuse_local_validation 'could not read local validation payload; repair the jailbox installation before retrying'
        return 1
    fi
    steps+=(session "$((8 + ${#writable[@]} + ${#hidden[@]} + ${#paths[@]}))"
        "$payload" "$mode" "$REMOTE_PATH" "$proxy" "$project_rw"
        "${#writable[@]}" "${#hidden[@]}" "$required_readonly_count"
        "${writable[@]}" "${hidden[@]}" "${paths[@]}" "$@")
    result=$(core_tool readiness "$SSH_CONFIG" "$CONTAINER_NAME" "${steps[@]}") || return 1
    case "$result" in
        'proof '*) refuse_forwarding_attachment ;;
        'session local') refuse_local_validation 'could not read local validation payload; repair the jailbox installation before retrying' ;;
        'session exit '*|'session transport '*)
            refuse_sandbox "SSH validation command failed (exit ${result##* }; transport or remote execution error)" ;;
        'downloader '*) refuse_downloader_sync 'stale managed downloader settings remain' ;;
        ok) return 0 ;;
        'session check identity') refuse_sandbox 'live SSH user differs from managed identity' ;;
        'session check authorized-keys') refuse_sandbox 'authorized_keys is unavailable' ;;
        'session check project-write') refuse_local_validation 'managed user cannot write the project; correct host project ownership and permissions before retrying' ;;
        'session check lane-write') refuse_local_validation 'managed user cannot write a declared writable lane; correct host ownership and permissions before retrying' ;;
        'session check hidden-mask') refuse_sandbox 'hidden path mask differs from policy' ;;
        'session check lane-mount') refuse_sandbox 'writable lane mount differs from policy' ;;
        'session check probe-cleanup') refuse_local_validation 'could not remove writable-lane readiness marker' ;;
        'session check sockets') refuse_sandbox 'runtime socket isolation could not be established' ;;
        'session check hardening') refuse_sandbox 'live process hardening could not be established' ;;
        'session check proxy-env') refuse_sandbox 'live SSH proxy settings differ from policy' ;;
        'session check direct-route') refuse_sandbox 'direct-route isolation could not be established' ;;
        *)
            for index in "${!paths[@]}"; do
                if [[ "$result" = "session check mount:$index" ]]; then
                    refuse_sandbox "read-only mount '${paths[index]}' could not be established"
                    return 1
                fi
            done
            refuse_sandbox 'invalid SSH validation response: expected one result; check shell startup files for unexpected output' ;;
    esac
    return 1
}

initialize_ssh_state() {
    [[ -n "$PROJECT_STATE_ROOT" && -n "$PROJECT_HASH" ]] || \
        die "internal error: SSH state requires initialized project state"
    LOCAL_PORT=""
    SSH_DIR="$PROJECT_STATE_ROOT/projects/$PROJECT_HASH"
    SSH_GENERATION_DIR="$SSH_DIR/ssh-generation"
    SSH_CONFIG="$SSH_GENERATION_DIR/ssh_config"
    KNOWN_HOSTS="$SSH_GENERATION_DIR/known_hosts"
    KEY_FILE="$SSH_GENERATION_DIR/key"
    SSHD_RUNTIME_DIR="$SSH_GENERATION_DIR/server"
}

select_ssh_port() {
    LOCAL_PORT=$(core_tool select-ssh-port "$SSH_DIR")
}

require_resume_port_available() {
    local free
    free=$(core_tool check-ssh-port "$LOCAL_PORT") || return 1
    case "$free" in
        true) ;;
        false) refuse_sandbox "local SSH port $LOCAL_PORT is in use. Free the port and launch again to resume this container" ;;
        *) die 'invalid SSH port availability result' ;;
    esac
}

remember_ssh_port() {
    core_tool store-ssh-port "$SSH_DIR" "$LOCAL_PORT" ||
        printf 'Warning: could not store local SSH port %s; the sandbox is ready.\n' "$LOCAL_PORT" >&2
}

assert_ssh_state_initialized() {
    [[ -n "$SSH_DIR" && -n "$SSH_CONFIG" && -n "$KNOWN_HOSTS" &&
        -n "$KEY_FILE" && -n "$SSHD_RUNTIME_DIR" && -n "$SSH_GENERATION_DIR" ]] || \
        die "internal error: SSH state is not initialized"
}

SSH_STOP_GUIDANCE="Run 'jailbox stop'. It keeps persistent homes and deletes ephemeral homes"

ssh_state_error() {
    printf 'Error: SSH generation %s.%s\n' "$1" "${2:+ $2}" >&2
    return 1
}

# An unsafe state path survives both stop and up, so naming the offending
# component and the manual fix is the only recovery a caller can act on.
ssh_state_path_error() {
    printf "Error: SSH state path '%s' %s; jailbox will not read or remove credentials through it.\n" "$1" "$2" >&2
    printf "Replace that path with a real directory, or point XDG_STATE_HOME at one. %s\n" "$RELAUNCH_GUIDANCE" >&2
    return 1
}

# Never traverse a substituted directory while reading or removing secrets.
# Host ancestors may include /tmp; StrictModes parents inside the container
# are validated separately by the entrypoint.
validate_ssh_state_path() {
    local path="$SSH_DIR"
    if contains_control_character "$path"; then
        ssh_state_path_error "$SSH_DIR" "contains an ASCII control character"
        return 1
    fi
    [[ "$path" = /* ]] || { ssh_state_path_error "$SSH_DIR" 'is not absolute'; return 1; }
    while [ "$path" != / ]; do
        [ ! -L "$path" ] || { ssh_state_path_error "$path" 'is a symlink'; return 1; }
        if [[ -e "$path" && ! -d "$path" ]]; then
            ssh_state_path_error "$path" 'is not a directory'; return 1
        fi
        # Strip a component without normalizing dot segments or following links.
        path=${path%/*}
        while [[ "$path" = */ ]]; do path=${path%/}; done
        path=${path:-/}
    done
}

ssh_generation_present() {
    local path
    # Include the pre-generation layout and interrupted preparation directories.
    for path in "$SSH_GENERATION_DIR" "$SSH_DIR"/.ssh-generation.* \
        "$SSH_DIR/key" "$SSH_DIR/key.pub" "$SSH_DIR/known_hosts" \
        "$SSH_DIR/known_hosts.old" "$SSH_DIR/ssh_config" "$SSH_DIR/sshd-runtime"; do
        if [ -e "$path" ] || [ -L "$path" ]; then return 0; fi
    done
    return 1
}

require_ssh_generation_absent() {
    assert_ssh_state_initialized
    validate_ssh_state_path || return 1
    if ssh_generation_present; then
        ssh_state_error "is orphaned; refusing to overwrite existing material"
        return 1
    fi
}

remove_ssh_generation() {
    assert_ssh_state_initialized
    validate_ssh_state_path || return 1
    rm -rf -- "$SSH_GENERATION_DIR" "$SSH_DIR"/.ssh-generation.* \
        "$SSH_DIR/key" "$SSH_DIR/key.pub" "$SSH_DIR/known_hosts" \
        "$SSH_DIR/known_hosts.old" "$SSH_DIR/ssh_config" "$SSH_DIR/sshd-runtime"
}

# A private staging directory and one rename publish all credentials together.
# The subshell owns preparation cleanup even when a command exits via errexit.
create_ssh_generation() (
    set -e
    require_ssh_generation_absent || exit 1
    umask 077
    if [ -d "$SSH_DIR" ]; then
        validate_ssh_file "$SSH_DIR" 700 directory || {
            ssh_state_error 'has unsafe directory metadata'; exit 1;
        }
    else
        mkdir -p "$SSH_DIR" || exit 1
    fi
    stage=$(mktemp -d "$SSH_DIR/.ssh-generation.XXXXXXXX") || exit 1
    cleanup_ssh_stage() {
        if ! rm -rf -- "$stage"; then
            echo "Error: SSH preparation cleanup failed. $SSH_STOP_GUIDANCE. $RELAUNCH_GUIDANCE" >&2
            exit 1
        fi
    }
    trap cleanup_ssh_stage EXIT
    trap 'exit 1' HUP INT TERM
    mkdir "$stage/server" || exit 1
    ssh-keygen -t ed25519 -f "$stage/key" -N '' -C jailbox-client -q || exit 1
    ssh-keygen -t ed25519 -f "$stage/server/ssh_host_ed25519_key" -N '' -C jailbox-server -q || exit 1
    cp "$stage/key.pub" "$stage/server/authorized_keys" || exit 1
    chmod 600 "$stage/key" "$stage/server/ssh_host_ed25519_key" "$stage/server/authorized_keys" || exit 1
    chmod 644 "$stage/key.pub" "$stage/server/ssh_host_ed25519_key.pub" || exit 1
    printf '[localhost]:%s %s\n' "$LOCAL_PORT" "$(cat "$stage/server/ssh_host_ed25519_key.pub")" > "$stage/known_hosts" || exit 1
    write_ssh_host_block > "$stage/ssh_config" || exit 1
    validate_ssh_generation "$stage" || exit 1
    mv -- "$stage" "$SSH_GENERATION_DIR" || exit 1
)

ssh_file_metadata() {
    local -n result=$1
    shift
    result=$(stat -c '%u:%a' "$@" 2>/dev/null) || result=$(stat -f '%u:%Lp' "$@")
}

# Read-only metadata predicate: 0 valid, nonzero invalid or unobservable. The
# caller supplies context and refusal guidance; this helper never repairs files.
validate_ssh_file() {
    local path="$1" mode="$2" kind="$3" metadata
    [ ! -L "$path" ] || return 1
    if [ "$kind" = directory ]; then
        [ -d "$path" ] || return 1
    else
        [[ -f "$path" && -s "$path" ]] || return 1
    fi
    if [[ $# -eq 4 ]]; then
        metadata=$4
    else
        ssh_file_metadata metadata "$path" || return 1
    fi
    [ "$metadata" = "${MY_UID:-$EUID}:$mode" ]
}

# The engine writes the container-ID receipt under the caller's umask, so its
# exact mode is not jailbox's to dictate. Require an owned, non-shared regular
# file instead: the 0700 generation directory already bounds who can reach it,
# and group or other write access is what would let another account forge the
# recorded identity.
validate_ssh_receipt() {
    local path="$SSH_GENERATION_DIR/container-id" metadata mode
    [ ! -L "$path" ] || return 1
    [[ -f "$path" && -s "$path" ]] || return 1
    ssh_file_metadata metadata "$path" || return 1
    [ "${metadata%%:*}" = "${MY_UID:-$EUID}" ] || return 1
    mode=${metadata#*:}
    # Validate before the arithmetic context so stat output cannot be evaluated.
    case "$mode" in ''|*[!0-7]*) return 1 ;; esac
    [ "$((8#$mode & 8#022))" -eq 0 ]
}

# Read through EOF to preserve all trailing newlines. A successful read found
# a NUL delimiter, which these text files must never contain.
read_ssh_text() {
    local -n contents=$2
    contents=
    [[ -r "$1" ]] && ! IFS= read -r -d '' contents < "$1" && [[ -n "$contents" ]]
}

validate_ssh_pair() {
    local key="$1" public="$2" derived type bytes rest published
    derived=$(ssh-keygen -y -P '' -f "$key" 2>/dev/null) || return 1
    # Comments are not identity, but extra records or an unterminated line are invalid.
    [[ "$public" = *$'\n' && "${public%$'\n'}" != *$'\n'* ]] || return 1
    read -r type bytes rest <<< "${public%$'\n'}" || return 1
    published="$type $bytes"
    [[ "$derived" = "$published" || "${derived% *}" = "$published" ]]
}

# Expected session configuration comes from validated policy and the live
# network. No file is sourced, repaired, or passed to ssh before comparison.
# Returns nonzero with a diagnostic for invalid/unreadable material; missing
# required initialization exits. Container binding and live readiness are separate.
validate_ssh_generation() {
    local root="${1:-$SSH_GENERATION_DIR}" path mode kind metadata public client expected_config actual i
    local -a relative=(key key.pub known_hosts ssh_config server/authorized_keys
        server/ssh_host_ed25519_key server/ssh_host_ed25519_key.pub)
    local -a paths=() records=() observed=()
    assert_ssh_state_initialized
    validate_ssh_state_path || return 1
    paths=("$SSH_DIR" "$root" "$root/server")
    for path in "${relative[@]}"; do paths+=("$root/$path"); done
    if ssh_file_metadata metadata "${paths[@]}" 2>/dev/null; then
        mapfile -t records <<< "$metadata"
    fi
    for i in "${!paths[@]}"; do
        path=${paths[i]}
        mode=700 kind=directory
        if ((i >= 3)); then
            mode=600 kind=file
            [[ "$path" != *.pub ]] || mode=644
        fi
        observed=()
        if [[ ${#records[@]} -eq ${#paths[@]} ]]; then
            observed=("${records[i]}")
        fi
        # On an unsuccessful aggregate read, locate the original per-path
        # diagnostic. A successful retry does not authorize reuse.
        validate_ssh_file "$path" "$mode" "$kind" "${observed[@]}" && continue
        if ((i < 3)); then
            ssh_state_error 'has unsafe directory metadata'
        else
            ssh_state_error "has invalid ${relative[i-3]} metadata"
        fi
        return 1
    done
    [[ ${#records[@]} -eq ${#paths[@]} ]] || { ssh_state_error 'has unsafe directory metadata'; return 1; }
    read_ssh_text "$root/server/ssh_host_ed25519_key.pub" public || { ssh_state_error 'could not read server public key'; return 1; }
    expected_config=$(write_ssh_host_block && printf '.') || { ssh_state_error 'could not render expected client configuration'; return 1; }
    if ! { read_ssh_text "$root/key.pub" client &&
        validate_ssh_pair "$root/key" "$client" &&
        validate_ssh_pair "$root/server/ssh_host_ed25519_key" "$public" &&
        read_ssh_text "$root/server/authorized_keys" actual && [[ "$actual" = "$client" ]] &&
        read_ssh_text "$root/known_hosts" actual && [[ "$actual" = "[localhost]:$LOCAL_PORT $public" ]] &&
        read_ssh_text "$root/ssh_config" actual && [[ "$actual" = "${expected_config%.}" ]]; }; then
        ssh_state_error 'has inconsistent keys, pin, or SSH configuration'
        return 1
    fi
}

validate_ssh_resume() {
    local recorded actual problem
    validate_ssh_generation || return 1
    validate_ssh_receipt || { ssh_state_error 'has invalid container identity metadata'; return 1; }
    recorded=$(cat "$SSH_GENERATION_DIR/container-id") || { ssh_state_error 'could not read container identity'; return 1; }
    [[ "$recorded" =~ ^[a-f0-9]{64}$ ]] || { ssh_state_error 'has invalid container identity'; return 1; }
    # Read the live ID after the receipt, as before. A concurrent stop/up can
    # replace both the named container and the pin behind the same SSH config
    # path. An SSH handshake can then succeed with the replacement's pin.
    actual=$(podman container inspect "$CONTAINER_NAME" --format '{{.Id}}') ||
        { ssh_state_error 'container identity inspection failed'; return 1; }
    [[ "$recorded" = "$actual" ]] || { ssh_state_error 'belongs to a different container'; return 1; }
    problem=$(core_tool ssh-container "$CONTAINER_NAME" "$recorded" "$SSH_GENERATION_DIR" "$SSHD_RUNTIME_DIR" \
        "${NETWORK_STATE[proxy_url]}" <<< "$RESOURCE_SNAPSHOT") || return 1
    [[ -z "$problem" ]] || { ssh_state_error "$problem"; return 1; }
}


ssh_config_quote() {
    local value=$1
    local -n quoted_result=$2
    value="${value//\\/\\\\}"
    value="${value//\"/\\\"}"
    # shellcheck disable=SC2034 # The nameref assigns the caller's quoted path.
    quoted_result="\"$value\""
}

write_ssh_host_block() {
    local key hosts
    ssh_config_quote "$KEY_FILE" key
    ssh_config_quote "$KNOWN_HOSTS" hosts
    printf '%s\n' \
        "Host $CONTAINER_NAME" \
        '    HostName localhost' \
        "    Port $LOCAL_PORT" \
        "    User $MANAGED_USER" \
        "    IdentityFile $key" \
        '    IdentitiesOnly yes' \
        '    PreferredAuthentications publickey' \
        '    PasswordAuthentication no' \
        '    StrictHostKeyChecking yes' \
        "    UserKnownHostsFile $hosts" \
        '    GlobalKnownHostsFile /dev/null' \
        '    UpdateHostKeys no' \
        '    BatchMode yes' \
        '    ForwardAgent no' \
        '    ForwardX11 no' || return 1
    write_ssh_setenv '    '
}

write_ssh_setenv() {
    local indent="$1" env_pair setenv_line=""
    for env_pair in "${NETWORK_SSH_SESSION_ENV[@]}"; do
        setenv_line="${setenv_line:+$setenv_line }$env_pair"
    done
    if [ -n "$setenv_line" ]; then
        # Both OpenSSH client and server use only the first SetEnv directive.
        # Keep every variable on one line so none silently disappear.
        printf '%sSetEnv %s\n' "$indent" "$setenv_line"
    fi
}

print_ssh_config_instructions() {
    printf 'SSH config path: %s\nHost alias: %s\n' "$SSH_CONFIG" "$CONTAINER_NAME"
    if [ -e "$SSH_CONFIG" ] || [ -L "$SSH_CONFIG" ]; then
        printf 'Config path exists: yes\n'
    else
        printf 'Config path exists: no\n'
    fi
    printf 'Path existence does not establish safe attachment; use connection-info for validated metadata.\n'
    # Include expands glob patterns, tilde and tokens even inside quotes.
    if contains_control_character "$SSH_CONFIG" || [[ "$SSH_CONFIG" != /* || "$SSH_CONFIG" = *[\*\?\[\]%\$]* ]]; then
        printf 'This path cannot be represented safely in an SSH Include instruction.\n'
        return 0
    fi
    local quoted
    ssh_config_quote "$SSH_CONFIG" quoted
    printf 'Manual ~/.ssh/config instruction:\n  Include %s\n' "$quoted"
}

wait_for_ssh() {
    local i SSH_READY
    echo "⏳ Waiting for sshd..."
    SSH_READY=false
    for ((i = 1; i <= 30; i++)); do
        if ssh -F "$SSH_CONFIG" -o ConnectTimeout=1 "$CONTAINER_NAME" true 2>/dev/null; then
            echo "✅ SSH is up (attempt $i)"
            SSH_READY=true
            break
        fi
        sleep 1
    done

    if [ "$SSH_READY" = false ]; then
        echo "Error: sshd did not become ready in time. Check container logs:" >&2
        echo "  podman logs $CONTAINER_NAME" >&2
        podman logs "$CONTAINER_NAME" >&2 || true
        exit 1
    fi
}
