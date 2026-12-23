#!/bin/bash
set -euo pipefail

TEST_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
JAILBOX_DIR="$(cd "$TEST_DIR/../.." && pwd)"

# shellcheck source=tests/lib/core.sh
source "$JAILBOX_DIR/tests/lib/core.sh" "$JAILBOX_DIR/src"

PASSED=0
FAILED=0
LAUNCH_STATE_DIRS=()

pass() { echo "  ✅ $*"; PASSED=$((PASSED + 1)); }
fail() { echo "  ❌ $*"; FAILED=$((FAILED + 1)); }

assert_contains() {
    local name="$1" file="$2" expected="$3"

    if grep -Fq "$expected" "$file"; then
        pass "$name"
    else
        fail "$name (missing '$expected')"
    fi
}

assert_not_contains() {
    local name="$1" file="$2" unexpected="$3"

    if grep -Fq "$unexpected" "$file"; then
        fail "$name (found '$unexpected')"
    else
        pass "$name"
    fi
}

assert_no_gitconfig_mount() {
    local name="$1" joined

    joined="${GITCONFIG_MOUNT[*]-}"
    case "$joined" in
        *".gitconfig"*)
            fail "$name (got: $joined)"
            ;;
        *)
            pass "$name"
            ;;
    esac
}

# A well-formed digest value; the digest's own suite covers how it is computed.
TEST_CONFIG_DIGEST=$(printf 'runtime-mounts' | sha256sum | cut -d' ' -f1)

assert_launch_state_rejects() {
    local name="$1" expected="$2" output

    if output=$(assert_container_launch_state 2>&1); then
        fail "$name"
    elif grep -Fq "$expected" <<< "$output"; then
        pass "$name"
    else
        fail "$name (got: $output)"
    fi
}

with_valid_launch_state() {
    local state_dir

    state_dir=$(mktemp -d)
    LAUNCH_STATE_DIRS+=("$state_dir")
    JAILBOX_IMAGE="jailbox-test-image"
    declare -gA NETWORK_STATE=([selected_network]="jailbox-test-network" [proxy_url]="")
    ROOTFS_FLAG=(--read-only)
    SSHD_RUNTIME_DIR="$state_dir/sshd"
    SSH_GENERATION_DIR="$state_dir/generation"
    KEY_FILE="$state_dir/key"
    LOCAL_PORT="50222"
    CONTAINER_NAME="jailbox-test"
    VOLUME_NAME="jailbox-test-home"
    PROJECT_DIR="$state_dir/project"
    REMOTE_PATH="/home/jailbox/project"
    CONFIG_DIGEST="$TEST_CONFIG_DIGEST"
    CONFIG_DIGEST_LABEL_ARGS=(--label "$CONFIG_DIGEST_LABEL=$TEST_CONFIG_DIGEST")
    PROJECT_PATH_POLICY_READY=true
    mkdir -p "$SSHD_RUNTIME_DIR" "$PROJECT_DIR"
    : > "$SSHD_RUNTIME_DIR/authorized_keys"
}

cleanup_launch_state() {
    local state_dir

    for state_dir in "${LAUNCH_STATE_DIRS[@]}"; do
        rm -rf "$state_dir"
    done
}

trap cleanup_launch_state EXIT

test_container_launch_preconditions() {
    with_valid_launch_state
    if assert_container_launch_state; then
        pass "complete container launch state accepted"
    else
        fail "complete container launch state accepted"
    fi
    PROJECT_PATH_POLICY_READY=false
    assert_launch_state_rejects "missing path policy rejected" "project path policy has not been finalized"
    with_valid_launch_state
    EFFECTIVE_READONLY_PATHS=(fixture)
    assert_launch_state_rejects "missing assembled mounts rejected" "assembled project mount arguments"
    EFFECTIVE_READONLY_PATHS=()

    JAILBOX_IMAGE=""
    assert_launch_state_rejects "missing image state rejected" "initialized image state"
    with_valid_launch_state
    NETWORK_STATE[selected_network]=""
    assert_launch_state_rejects "missing network state rejected" "initialized network state"
    with_valid_launch_state
    ROOTFS_FLAG=()
    assert_launch_state_rejects "missing rootfs state rejected" "read-only rootfs state"
    with_valid_launch_state
    rm -f "$SSHD_RUNTIME_DIR/authorized_keys"
    assert_launch_state_rejects "missing SSH credentials rejected" "initialized SSH credentials"
    with_valid_launch_state
    LOCAL_PORT="invalid"
    assert_launch_state_rejects "invalid SSH port rejected" "valid SSH port"
    with_valid_launch_state
    initialize_config_digest_state
    assert_launch_state_rejects "missing configuration digest rejected" \
        "computed configuration digest"
    with_valid_launch_state
    CONFIG_DIGEST="not-a-digest"
    assert_launch_state_rejects "malformed configuration digest rejected" \
        "computed configuration digest"
}

assert_argv_line() {
    local name="$1" file="$2" expected="$3"

    if grep -Fxq -e "$expected" "$file"; then
        pass "$name"
    else
        fail "$name (no argument exactly '$expected')"
    fi
}

# Launch the container against a stub podman that records its argv, so the
# resource flags can be asserted byte-for-byte.
run_launch_with_stub_podman() {
    local stub_dir="$1" argv_file="$2"

    printf '#!/bin/bash\nprintf "%%s\\n" "$@" > %q\n' "$argv_file" > "$stub_dir/podman"
    chmod +x "$stub_dir/podman"
    (
        PATH="$stub_dir:$PATH"
        start_jailbox_container >/dev/null
    )
}

test_resource_limit_flags() {
    local stub_dir argv_file

    with_valid_launch_state
    MANAGED_USER="jailbox"
    MANAGED_ID=1001
    GITCONFIG_MOUNT=()
    PROJECT_MOUNTS=()
    stub_dir=$(mktemp -d)
    LAUNCH_STATE_DIRS+=("$stub_dir")
    argv_file="$stub_dir/argv"

    apply_config_defaults
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    assert_argv_line "host identity maps to selected image identity" "$argv_file" '--userns=keep-id:uid=1001,gid=1001'
    assert_argv_line "process uses selected UID and primary GID" "$argv_file" '1001:1001'
    assert_argv_line "default memory flag byte-identical" "$argv_file" "--memory=4g"
    assert_argv_line "default cpu flag byte-identical" "$argv_file" "--cpus=2"
    assert_argv_line "default pids flag byte-identical" "$argv_file" "--pids-limit=256"
    assert_argv_line "path policy mount is read-only" "$argv_file" "$SSH_GENERATION_DIR/path-policy:/run/jailbox:ro,Z"
    assert_argv_line "authentication mount is read-only" "$argv_file" "$SSHD_RUNTIME_DIR:/run/jailbox-sshd:ro,Z"
    assert_argv_line "daemon state uses managed-user tmpfs" "$argv_file" \
        "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true"
    assert_argv_line "creation records its container ID" "$argv_file" "$SSH_GENERATION_DIR/container-id"
    assert_argv_line "host proxy inheritance is disabled" "$argv_file" '--http-proxy=false'
    assert_argv_line "unfiltered startup receives an explicit empty proxy" "$argv_file" 'JAILBOX_SSH_PROXY_URL='
    assert_not_contains "client files are not mounted" "$argv_file" "$KEY_FILE"
    assert_argv_line "container carries the configuration digest label" "$argv_file" \
        "$CONFIG_DIGEST_LABEL=$TEST_CONFIG_DIGEST"

    assert_argv_line "empty writable policy preserves base spelling" "$argv_file" "$PROJECT_DIR:$REMOTE_PATH:Z,rprivate"
    SELECTED_DEV_CONTAINERFILE_INPUT=""
    mkdir -p "$PROJECT_DIR/lane/protected"
    set_config_array WRITABLE_PATHS lane
    READONLY_PATHS=(lane/protected)
    build_project_mounts
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    assert_argv_line "nonempty writable policy makes base read-only" "$argv_file" "$PROJECT_DIR:$REMOTE_PATH:Z,ro,rprivate"
    assert_argv_line "declared lane is read-write" "$argv_file" "$PROJECT_DIR/lane:$REMOTE_PATH/lane:Z,rw,rprivate"
    local base_line lane_line protected_line
    base_line=$(grep -nFx "$PROJECT_DIR:$REMOTE_PATH:Z,ro,rprivate" "$argv_file")
    lane_line=$(grep -nFx "$PROJECT_DIR/lane:$REMOTE_PATH/lane:Z,rw,rprivate" "$argv_file")
    protected_line=$(grep -nFx "$PROJECT_DIR/lane/protected:$REMOTE_PATH/lane/protected:Z,ro,rprivate" "$argv_file")
    if (( ${base_line%%:*} < ${lane_line%%:*} && ${lane_line%%:*} < ${protected_line%%:*} )); then
        pass 'base, writable lanes, protected overlays mount in that order'
    else
        fail 'incorrect writable mount ordering'
    fi
    mkdir -p "$PROJECT_DIR/lane/protected/generated/policy/output"
    READONLY_PATHS=(lane/protected/generated/policy lane/protected)
    set_config_array WRITABLE_PATHS lane/protected/generated/policy/output lane/protected/generated lane
    build_project_mounts
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    local path mode line previous=0
    for path in '' lane lane/protected lane/protected/generated lane/protected/generated/policy lane/protected/generated/policy/output; do
        case "$path" in
            ''|lane/protected|lane/protected/generated/policy) mode=ro ;;
            *) mode=rw ;;
        esac
        line=$(grep -nFx "$PROJECT_DIR${path:+/$path}:$REMOTE_PATH${path:+/$path}:Z,$mode,rprivate" "$argv_file")
        [[ ${line%%:*} -gt "$previous" ]] || fail 'alternating overlays are not parent-first'
        previous=${line%%:*}
    done
    pass 'launch preserves alternating exceptions independent of input order'
    HIDDEN_PATHS=(lane/protected)
    build_project_mounts
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    assert_argv_line "native masks form one literal option" "$argv_file" "mask=$REMOTE_PATH/lane/protected"
    assert_not_contains "hidden path has no overlay" "$argv_file" "$PROJECT_DIR/lane/protected:"
    set_config_array WRITABLE_PATHS lane/protected/generated
    build_project_mounts
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    assert_argv_line 'fully suppressed writable policy keeps base read-only' "$argv_file" "$PROJECT_DIR:$REMOTE_PATH:Z,ro,rprivate"
    [[ -z ${PROJECT_MOUNTS[*]-} ]] || fail 'hidden descendants still have overlays'
    HIDDEN_MASK_OPTIONS=()
    assert_launch_state_rejects 'missing mask state rejected' 'initialized hidden masks'
    apply_config_defaults
    build_project_mounts

    MEMORY_LIMIT="1.5g"
    NETWORK_STATE[proxy_url]=http://10.240.32.2:8888
    CPU_LIMIT="0.5"
    PIDS_LIMIT="1024"
    run_launch_with_stub_podman "$stub_dir" "$argv_file"
    assert_argv_line "filtered startup receives the live endpoint" "$argv_file" 'JAILBOX_SSH_PROXY_URL=http://10.240.32.2:8888'
    assert_argv_line "configured memory value passed verbatim" "$argv_file" "--memory=1.5g"
    assert_argv_line "configured cpu value passed verbatim" "$argv_file" "--cpus=0.5"
    assert_argv_line "configured pids value passed verbatim" "$argv_file" "--pids-limit=1024"
    apply_config_defaults
}

test_initialize_container_runtime_state_clears_outputs() {
    PROJECT_PATH_POLICY_READY=true
    READONLY_PATHS=(stale)
    EFFECTIVE_READONLY_PATHS=(stale)
    PROJECT_MOUNTS=(stale)
    EFFECTIVE_WRITABLE_PATHS=(stale)
    EFFECTIVE_HIDDEN_PATHS=(stale)
    HIDDEN_MASK_OPTIONS=(stale)
    GITCONFIG_MOUNT=(stale)
    ROOTFS_FLAG=(stale)

    initialize_container_runtime_state
    [[ "$PROJECT_PATH_POLICY_READY" = false ]] || fail 'policy readiness was not cleared'
    [[ -z ${HIDDEN_MASK_OPTIONS[*]-} ]] || fail 'hidden mask state was not cleared'

    if [[ "${READONLY_PATHS[*]}" = stale && "${#EFFECTIVE_READONLY_PATHS[@]}" -eq 0 && \
        "${#PROJECT_MOUNTS[@]}" -eq 0 && \
        "${#EFFECTIVE_WRITABLE_PATHS[@]}" -eq 0 && "${#EFFECTIVE_HIDDEN_PATHS[@]}" -eq 0 && \
        "${#GITCONFIG_MOUNT[@]}" -eq 0 && "${#ROOTFS_FLAG[@]}" -eq 0 ]]; then
        pass "runtime initialization preserves config and clears outputs"
    else
        fail "runtime initialization preserves config and clears outputs"
    fi
}

with_project_state() {
    PROJECT_DIR=$(mktemp -d)
    HOME=$(mktemp -d)
    XDG_CONFIG_HOME=$(mktemp -d)
    XDG_STATE_HOME=$(mktemp -d)
    # macOS temporary paths can traverse /var, a symlink rejected for SSH state.
    XDG_STATE_HOME=$(cd "$XDG_STATE_HOME" && pwd -P)
    GIT_CONFIG_NOSYSTEM=1
    GIT_CONFIG_GLOBAL="$HOME/.gitconfig"
    export HOME XDG_CONFIG_HOME XDG_STATE_HOME GIT_CONFIG_NOSYSTEM GIT_CONFIG_GLOBAL
    MANAGED_USER="jailbox"
    MANAGED_ID=1001
    initialize_project_names
    initialize_ssh_state
}

cleanup_project_state() {
    rm -rf "$PROJECT_DIR" "$HOME" "$XDG_CONFIG_HOME" "$XDG_STATE_HOME"
}

test_minimal_gitconfig_mount() {
    local gitconfig_file joined

    with_project_state
    git config --global user.name "Jailbox User"
    git config --global user.email "jailbox@example.test"
    git config --global alias.co checkout
    git config --global credential.helper store

    configure_runtime_mounts
    gitconfig_file="$SSH_DIR/gitconfig"
    joined="${GITCONFIG_MOUNT[*]-}"

    case "$joined" in
        *"$gitconfig_file:/home/jailbox/.gitconfig:ro"*)
            pass "generated gitconfig is mounted read-only"
            ;;
        *)
            fail "generated gitconfig is mounted read-only (got: $joined)"
            ;;
    esac
    case "$joined" in
        *"$HOME/.gitconfig"*)
            fail "host gitconfig is not mounted directly"
            ;;
        *)
            pass "host gitconfig is not mounted directly"
            ;;
    esac

    assert_contains "git identity name copied" "$gitconfig_file" 'name = "Jailbox User"'
    assert_contains "git identity email copied" "$gitconfig_file" 'email = "jailbox@example.test"'
    assert_not_contains "git alias omitted" "$gitconfig_file" "[alias]"
    assert_not_contains "credential helper omitted" "$gitconfig_file" "[credential]"

    cleanup_project_state
}

test_no_identity_gets_no_mount() {
    with_project_state
    git config --global alias.co checkout

    configure_runtime_mounts

    assert_no_gitconfig_mount "gitconfig is not mounted without identity"
    if [ -e "$SSH_DIR/gitconfig" ]; then
        fail "empty generated gitconfig is not left behind"
    else
        pass "empty generated gitconfig is not left behind"
    fi

    cleanup_project_state
}

main() {
    echo "runtime mounts tests"
    echo ""

    test_container_launch_preconditions
    test_resource_limit_flags
    test_initialize_container_runtime_state_clears_outputs

    if ! command -v git >/dev/null 2>&1; then
        echo "git not found; skipping runtime mounts tests"
        return 0
    fi

    test_minimal_gitconfig_mount
    test_no_identity_gets_no_mount
    (
        with_project_state
        trap cleanup_project_state EXIT
        mkdir() { echo 'injected mkdir failure' >&2; return 42; }
        validate_ssh_file() { touch "$PROJECT_DIR/validated"; return 0; }
        generate_minimal_gitconfig() { touch "$PROJECT_DIR/generated"; }
        for mode in 0022 0002; do
            umask "$mode"
            if configure_runtime_mounts 2> "$PROJECT_DIR/error"; then exit 1; fi
            grep -q 'injected mkdir failure' "$PROJECT_DIR/error"
            [[ ! -e "$PROJECT_DIR/validated" && ! -e "$PROJECT_DIR/generated" ]]
            [[ "${LAUNCH_ATTEMPTED_HOST_PATHS[*]}" == *"$SSH_DIR"* ]]
        done
    )
    pass 'failed runtime directory creation stops conditional mount preparation and retains rollback tracking'
    (
        source "$JAILBOX_DIR/tests/lib/file-publication.sh"
        with_project_state
        trap cleanup_project_state EXIT
        command git config --global user.name 'Publication Test'
        command git config --global user.email 'publication@example.invalid'
        # shellcheck disable=SC2329
        write_identity() { generate_minimal_gitconfig "$SSH_DIR/gitconfig"; }
        assert_file_publication write_identity "$SSH_DIR/gitconfig"
        rm "$SSH_DIR/gitconfig"
        (
            core_tool() { printf partial; return 42; }
            if configure_runtime_mounts; then exit 1; fi
            [[ -z "${GITCONFIG_MOUNT[*]-}" && ! -e "$SSH_DIR/gitconfig" ]]
        )
        command git config --global --unset-all user.name
        command git config --global --unset-all user.email
        printf 'existing\n' > "$SSH_DIR/gitconfig"
        configure_runtime_mounts
        [[ ! -e "$SSH_DIR/gitconfig" && -z "${GITCONFIG_MOUNT[*]-}" ]]
        ln -s "$HOME/.gitconfig" "$SSH_DIR/gitconfig"
        if (configure_runtime_mounts) 2>/dev/null; then exit 1; fi
        [[ -L "$SSH_DIR/gitconfig" ]]
    )
    pass 'identity publication preserves destination and caller state across failures and signals'

    echo ""
    if [ "$FAILED" -eq 0 ]; then
        echo "runtime mounts tests: $PASSED passed"
    else
        echo "runtime mounts tests: $PASSED passed, $FAILED failed"
        exit 1
    fi
}

main "$@"
