#!/bin/bash
# shellcheck disable=SC2034,SC2329,SC2154 # Callers initialize and consume shared fixture state.
# Source once per fixture scope, before assigning fixture state or stubs.
# The argument is the runtime root (src/ in a checkout, bundle root installed).
SCRIPT_DIR=$1
api_config=$(python3 "$(dirname "${BASH_SOURCE[0]}")/../../scripts/lib/public_api.py" --list config) || exit 1
CONFIG_SCALAR_KEYS=()
CONFIG_ARRAY_KEYS=()
CONFIG_DEFAULTS=()
while IFS=' ' read -r kind entry; do
    case "$kind" in
        scalar) CONFIG_SCALAR_KEYS+=("${entry%%=*}"); CONFIG_DEFAULTS+=("$entry") ;;
        array) CONFIG_ARRAY_KEYS+=("${entry%%=*}") ;;
        *) exit 1 ;;
    esac
done <<< "$api_config"
# Resource fixtures invoke individual Go operations. Public command tests
# always use the native entry point.
fixture_operation() { "$CONVERGENCE_TEST_CORE" dev "$@"; }
die() { echo "Error: $*" >&2; exit 1; }
GIT_RELAY_ACTIVE=false
GIT_RELAY_DIR=''
RELAY_LAUNCH_COMMIT=''
declare -A NETWORK_STATE=([proxy_url]="")
RESOURCE_PROXY_GATEWAY=''
PROJECT_HASH=""
PROJECT_RESOURCE_PREFIX=""
PROJECT_STATE_ROOT=""
CONTAINER_NAME=""
PROXY_NAME=""
PROXY_IMAGE=""
VOLUME_NAME=""
NETWORK_NAME=""
MY_UID=""
MANAGED_USER="jailbox"
REMOTE_PATH="/home/jailbox/project"
CONFIG_DIGEST_LABEL="jailbox.config-digest"

initialize_project_names() {
    local identity
    identity=$(fixture_operation project-identity "$PROJECT_DIR") || die "could not derive project identity"
    PROJECT_HASH=${identity%%$'\t'*}
    PROJECT_RESOURCE_PREFIX=${identity#*$'\t'}
    [[ "$PROJECT_HASH" =~ ^[0-9a-f]{12}$ && "$PROJECT_RESOURCE_PREFIX" =~ ^jailbox-([a-z0-9-]+-)?$PROJECT_HASH$ ]] || die 'invalid project identity'
    PROJECT_STATE_ROOT="${XDG_STATE_HOME:-$HOME/.local/state}/jailbox"
    CONTAINER_NAME="$PROJECT_RESOURCE_PREFIX"
    PROXY_NAME="$PROJECT_RESOURCE_PREFIX-proxy"
    PROXY_IMAGE="$PROJECT_RESOURCE_PREFIX-proxy"
    VOLUME_NAME="$PROJECT_RESOURCE_PREFIX-home"
    NETWORK_NAME="$PROJECT_RESOURCE_PREFIX-net"
}

# Decode the complete successful reply in declaration order. Only trusted
# names from the Go declarations can be assignment targets. Values are literal.
load_environment_config() {
    local records key name value count i
    records=$(fixture_operation config-load) || return 1
    {
        for key in "${CONFIG_SCALAR_KEYS[@]}"; do
            IFS=$'\t' read -r name value && [[ "$name" = "$key" ]] || die 'invalid scalar configuration record'
            printf -v "$key" '%s' "$value" || return 1
        done
        for key in "${CONFIG_ARRAY_KEYS[@]}"; do
            IFS=$'\t' read -r name count && [[ "$name" = "$key" && "$count" =~ ^(0|[1-9][0-9]*)$ ]] || die 'invalid array configuration record'
            # shellcheck disable=SC2178
            local -n members="$key"
            members=()
            for ((i=0; i<count; i++)); do
                IFS= read -r value && [[ -n "$value" ]] || die 'missing configuration member'
                members+=("$value")
            done
        done
        IFS= read -r value && [[ "$value" = end ]] || die 'incomplete configuration reply'
    } <<< "$records"
}

initialize_config_digest_state() {
    CONFIG_DIGEST=""
    CONFIG_DIGEST_LABEL_ARGS=()
}

is_config_digest_value() {
    [[ "$1" =~ ^[0-9a-f]{64}$ ]]
}

compute_config_digest() {
    local result
    local -a fields
    result=$(project_config config-digest "$GIT_RELAY_ACTIVE" "$1") || return 1
    mapfile -t fields <<< "$result"
    is_config_digest_value "${fields[0]}" || die 'invalid configuration digest'
    SELECTED_DEV_CONTAINERFILE_INPUT=${fields[1]-}
    SELECTED_DEV_CONTAINERFILE=${fields[2]-}
    CONFIG_DIGEST=${fields[0]}
    CONFIG_DIGEST_LABEL_ARGS=(--label "$CONFIG_DIGEST_LABEL=$CONFIG_DIGEST")
}

assert_config_digest_ready() {
    if ! is_config_digest_value "${CONFIG_DIGEST:-}" ||
        [ "${#CONFIG_DIGEST_LABEL_ARGS[@]}" -ne 2 ]; then
        die "internal error: policy-bearing resources require a computed configuration digest"
    fi
}
environment_config_names() {
    compgen -A export JAILBOX_CONFIG_ || true
}
# Dev image discovery, validation, and wrapper-image build.

PROJECT_DEV_IMAGE=""
JAILBOX_IMAGE=""
PKG_MANAGER=""
SELECTED_DEV_CONTAINERFILE=""
SELECTED_DEV_CONTAINERFILE_INPUT=""
SELECTED_DEV_BUILD_CONTEXT=""
MANAGED_ID=""

initialize_dev_image_state() {
    PROJECT_DEV_IMAGE="${PROJECT_RESOURCE_PREFIX}-dev"
    JAILBOX_IMAGE="${PROJECT_RESOURCE_PREFIX}-image"
    PKG_MANAGER=""
    SELECTED_DEV_CONTAINERFILE=""
    SELECTED_DEV_CONTAINERFILE_INPUT=""
    SELECTED_DEV_BUILD_CONTEXT=""
    MANAGED_ID=""
}

assert_dev_image_state_initialized() {
    [[ -n "$PROJECT_DEV_IMAGE" && -n "$JAILBOX_IMAGE" ]] || \
        die "internal error: development image state is not initialized"
}

build_or_select_dev_image() {
    assert_dev_image_state_initialized
    if [ -n "$DEV_IMAGE" ]; then
        SELECTED_DEV_CONTAINERFILE=""
        SELECTED_DEV_CONTAINERFILE_INPUT=""
        SELECTED_DEV_BUILD_CONTEXT=""
        echo "📦 Using dev image: $DEV_IMAGE"
        PROJECT_DEV_IMAGE="$DEV_IMAGE"
        return 0
    fi

    validate_local_build_inputs "${CONFIG_DIGEST:+$SELECTED_DEV_CONTAINERFILE}" || return $?
    fixture_operation resource image-build "$PROJECT_DIR" "$PROJECT_DEV_IMAGE" "$SELECTED_DEV_CONTAINERFILE" \
        "$DEV_TARGET_STAGE" "$SELECTED_DEV_BUILD_CONTEXT"
}

# Shared local-only launch checks. DEV_IMAGE makes file/context inputs unused.
validate_local_build_inputs() {
    [ -z "$DEV_IMAGE" ] || return 0
    local inputs expected=${1:-}
    local -a fields
    inputs=$(project_config build-inputs) || return 1
    mapfile -t fields <<< "$inputs"
    [[ ${#fields[@]} = 3 && -n "${fields[0]}" && -n "${fields[1]}" && -n "${fields[2]}" ]] || die 'incomplete build inputs'
    # Recheck discovery and the build context without replacing the path
    # used to label resources if another candidate has taken precedence.
    if [[ -n "$expected" && "${fields[1]}" != "$expected" ]]; then
        die 'Containerfile selection changed during launch. Check the project build files and launch again.'
    fi
    SELECTED_DEV_CONTAINERFILE_INPUT=${fields[0]}
    SELECTED_DEV_CONTAINERFILE=${fields[1]}
    SELECTED_DEV_BUILD_CONTEXT=${fields[2]}
}

# Container observation, structure, mounts, and explicit start operations.

EFFECTIVE_READONLY_PATHS=()
EFFECTIVE_WRITABLE_PATHS=()
EFFECTIVE_HIDDEN_PATHS=()
PROJECT_ROOT_WRITABLE=true
RELAY_POLICY_RECORDS=''
PROJECT_POLICY_DECLARATIONS=''
PROJECT_PATH_POLICY_READY=false
EFFECTIVE_OVERLAYS=()

initialize_container_runtime_state() {
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    PROJECT_ROOT_WRITABLE=true
}

invalidate_project_mount_inventory() {
    EFFECTIVE_OVERLAYS=()
    EFFECTIVE_READONLY_PATHS=()
    EFFECTIVE_WRITABLE_PATHS=()
}

# Publish only a complete policy. Revalidate the original spellings again
# after image preparation.
finalize_project_path_policy() {
    local result records resolved kind path resolved_root='' published_root=''
    local -a readonly=() writable=() hidden=() publication=() overlays=()
    PROJECT_PATH_POLICY_READY=false
    invalidate_project_mount_inventory
    EFFECTIVE_HIDDEN_PATHS=()
    RELAY_POLICY_RECORDS=''
    PROJECT_POLICY_DECLARATIONS=''
    result=$(project_config config-policy "$GIT_RELAY_ACTIVE" "${1:-initialize}" "$SELECTED_DEV_CONTAINERFILE_INPUT") || return 1
    records=${result%%$'\nresolved\n'*}
    resolved=${result#*$'\nresolved\n'}
    [[ "$records" = root$'\t'* && "$resolved" != "$result" ]] || die 'incomplete resolved path policy'
    while IFS=$'\t' read -r kind path; do
        [[ -n "$path" ]] || die 'invalid resolved path policy record'
        case "$kind" in
            root) [[ -z "$published_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy root'
                published_root=$path; publication+=("$kind"$'\t'"$path") ;;
            ro|rw|review|anchor|hidden) publication+=("$kind"$'\t'"$path") ;;
            mount-root) [[ -z "$resolved_root" && ( "$path" = true || "$path" = false ) ]] || die 'invalid resolved path policy mount root'; resolved_root=$path ;;
            mount-ro) readonly+=("$path"); overlays+=("ro"$'\t'"$path") ;;
            mount-rw) writable+=("$path"); overlays+=("rw"$'\t'"$path") ;;
            mount-hidden) hidden+=("$path") ;;
            *) die 'invalid resolved path policy record' ;;
        esac
    done <<< "$resolved"
    [[ -n "$published_root" && -n "$resolved_root" ]] || die 'incomplete resolved path policy'
    RELAY_POLICY_RECORDS=$(printf '%s\n' "${publication[@]}") || return 1
    PROJECT_ROOT_WRITABLE=$resolved_root
    EFFECTIVE_HIDDEN_PATHS=("${hidden[@]}")
    PROJECT_POLICY_DECLARATIONS=$records
    EFFECTIVE_READONLY_PATHS=("${readonly[@]}")
    EFFECTIVE_WRITABLE_PATHS=("${writable[@]}")
    EFFECTIVE_OVERLAYS=("${overlays[@]}")
    PROJECT_PATH_POLICY_READY=true

}

assert_project_path_policy_ready() {
    if [[ ${PROJECT_PATH_POLICY_READY:-false} != true ]]; then
        printf 'Error: internal error: project path policy has not been finalized\n' >&2
        return 1
    fi
}

start_jailbox_container() {
    assert_project_path_policy_ready || return 1
    assert_config_digest_ready || return 1
    local source
    source=$(project_root_mount_source) || return 1
    echo "🚢 Starting jailbox..."
    fixture_operation resource run "$CONTAINER_NAME" "$SSH_GENERATION_DIR" "${CONFIG_DIGEST_LABEL_ARGS[1]}" \
        "$MANAGED_ID" "${NETWORK_STATE[selected_network]}" "${NETWORK_STATE[proxy_url]}" \
        "$VOLUME_NAME" "$MANAGED_USER" "$LOCAL_PORT" "$MEMORY_LIMIT" "$CPU_LIMIT" "$PIDS_LIMIT" \
        "$PROJECT_ROOT_WRITABLE" "$JAILBOX_IMAGE" "$source" "$REMOTE_PATH" \
        "${#EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}"
}

validate_development_mounts() {
    assert_project_path_policy_ready || return 1
    local mask source
    source=$(project_root_mount_source) || return 1
    mask=''
    if [[ -n "${EFFECTIVE_HIDDEN_PATHS[*]-}" ]]; then
        mask=$(fixture_operation resource mounts "$source" "$REMOTE_PATH" 0 "${EFFECTIVE_HIDDEN_PATHS[@]}") || return 1
        mask=${mask#*$'\t'}
    fi
    compatibility_result container-policy "$CONTAINER_NAME" "${1:-}" '' '' development \
        "$source" "$REMOTE_PATH" "/home/$MANAGED_USER" "$VOLUME_NAME" "$PROJECT_ROOT_WRITABLE" \
        "$SSH_GENERATION_DIR" "$SSHD_RUNTIME_DIR" "${NETWORK_STATE[proxy_url]}" "$mask" \
        "${#EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}"
}
validate_running_development() {
    validate_development_session full
}
check_readonly_mounts() {
    validate_development_session mounts
}
project_root_mount_source() {
    if [[ "$GIT_RELAY_ACTIVE" = true ]]; then
        printf '%s\n' "$GIT_RELAY_DIR/clone"
    else
        printf '%s\n' "$PROJECT_DIR"
    fi
}
publish_runtime_path_policy() {
    local relay_mode=off source
    assert_project_path_policy_ready || return 1
    assert_config_digest_ready
    [[ "$GIT_RELAY_ACTIVE" != true ]] || relay_mode=$GIT_RELAY
    source=$(project_root_mount_source) || return 1
    fixture_operation path-policy-file "$SSH_GENERATION_DIR/path-policy" "$relay_mode" "$CONFIG_DIGEST" \
        "$RELAY_LAUNCH_COMMIT" "$PROJECT_DIR" "$source" <<< "$PROJECT_POLICY_DECLARATIONS"
}
# SSH key/config generation and readiness waiting.

SSH_DIR=""
LOCAL_PORT=""
SSH_CONFIG=""
KNOWN_HOSTS=""
KEY_FILE=""
SSHD_RUNTIME_DIR=""
SSH_GENERATION_DIR=""


validate_development_session() {
    assert_project_path_policy_ready || return 1
    local mode=$1 result proxy='' source=''
    shift
    if [[ "$mode" != mounts && -n "${EGRESS_ALLOW[*]-}" ]]; then proxy=${NETWORK_STATE[proxy_url]}; fi
    if [[ -n "${EFFECTIVE_HIDDEN_PATHS[*]-}" ]]; then source=$(project_root_mount_source) || return 1; fi
    result=$(fixture_operation resource session "$SSH_CONFIG" "$CONTAINER_NAME" \
        "$SCRIPT_DIR/container/checks/validate-session.sh" "$mode" "$REMOTE_PATH" "$proxy" "$PROJECT_ROOT_WRITABLE" \
        "$source" "${PROJECT_DIR:-}" "${HOME_SETUP_SCRIPT:-}" "${SETUP_INPUT_SCRIPT:-}" \
        "${#EFFECTIVE_WRITABLE_PATHS[@]}" "${EFFECTIVE_WRITABLE_PATHS[@]}" \
        "${#EFFECTIVE_HIDDEN_PATHS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}" \
        "${#EFFECTIVE_READONLY_PATHS[@]}" "${EFFECTIVE_READONLY_PATHS[@]}" "$@") || return 1
    validation_result "$result"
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
assert_ssh_state_initialized() {
    [[ -n "$SSH_DIR" && -n "$SSH_CONFIG" && -n "$KNOWN_HOSTS" &&
        -n "$KEY_FILE" && -n "$SSHD_RUNTIME_DIR" && -n "$SSH_GENERATION_DIR" ]] || \
        die "internal error: SSH state is not initialized"
}
validate_ssh_state_path() { fixture_operation resource state-path "$SSH_DIR"; }
ssh_generation_present() {
    local result
    # On inspection failure callers must try explicit cleanup or report survivors.
    result=$(fixture_operation resource ssh-present "$SSH_DIR") || return 0
    [[ "$result" != false ]]
}
require_ssh_generation_absent() {
    assert_ssh_state_initialized
    fixture_operation resource ssh-absent "$SSH_DIR"
}
remove_ssh_generation() {
    assert_ssh_state_initialized
    fixture_operation resource ssh-remove "$SSH_DIR"
}
ssh_credentials() {
    assert_ssh_state_initialized
    fixture_operation resource "$1" "$SSH_DIR" "$CONTAINER_NAME" "$LOCAL_PORT" "$MANAGED_USER" "${NETWORK_STATE[proxy_url]:-}"
}
create_ssh_generation() { ssh_credentials ssh-create; }
validate_ssh_generation() { ssh_credentials ssh-validate; }
validate_ssh_resume() { ssh_credentials ssh-resume <<< "$RESOURCE_SNAPSHOT"; }
validate_ssh_file() { fixture_operation resource file "$@"; }
validate_proxy_ready() {
    [[ -n "${EGRESS_ALLOW[*]-}" ]] || return 0
    local result
    result=$(fixture_operation resource proxy-ready "$SCRIPT_DIR/container/checks" "$RESOURCE_PROXY_GATEWAY" \
        "$PROXY_NAME" "${NETWORK_STATE[proxy_url]}" "${EGRESS_ALLOW[@]}") || return 1
    validation_result "$result"
}
validation_result() {
    case "$1" in
        ok) return 0 ;;
        'refuse '*) refuse_sandbox "${1#refuse }" ;;
        *) die "$1" ;;
    esac
    return 1
}


# Inspect the same Go mount arguments used at launch and supply them to passive probes.
build_project_mounts() {
    local source result mask
    local -a options
    PROJECT_MOUNTS=()
    HIDDEN_MASK_OPTIONS=()
    finalize_project_path_policy "${1:-initialize}" || return 1
    source=$(project_root_mount_source) || return 1
    result=$(fixture_operation resource mounts "$source" "$REMOTE_PATH" "${#EFFECTIVE_OVERLAYS[@]}" \
        "${EFFECTIVE_OVERLAYS[@]}" "${EFFECTIVE_HIDDEN_PATHS[@]}") || return 1
    mapfile -t options <<< "$result"
    [[ "${options[0]}" = mask$'\t'* ]] || die 'incomplete mount arguments'
    mask=${options[0]#*$'\t'}
    # shellcheck disable=SC2034 # Read by path-policy tests and runtime-security probes.
    [[ -z "$mask" ]] || HIDDEN_MASK_OPTIONS=(--security-opt "$mask")
    # shellcheck disable=SC2034 # Read by mount tests and runtime-security probes.
    PROJECT_MOUNTS=("${options[@]:1}")
}

# Pass fixture overrides to the Go configuration parser.
apply_config_defaults() {
    local entry key
    for entry in "${CONFIG_DEFAULTS[@]}"; do
        key=${entry%%=*}
        printf -v "$key" '%s' "${entry#*=}"
    done
    for key in "${CONFIG_ARRAY_KEYS[@]}"; do
        set_config_array "$key"
    done
}

set_config_array() {
    local -n target="$1"
    shift
    # shellcheck disable=SC2034
    target=("$@")
}

project_config() (
    local name key i operation=$1
    shift
    while IFS= read -r name; do unset "$name"; done < <(environment_config_names)
    for key in "${CONFIG_SCALAR_KEYS[@]}"; do
        export "JAILBOX_CONFIG_$key=${!key}"
    done
    for key in "${CONFIG_ARRAY_KEYS[@]}"; do
        local -n items="$key"
        for i in "${!items[@]}"; do
            export "JAILBOX_CONFIG_${key}_$i=${items[i]}"
        done
    done
    fixture_operation "$operation" "$PROJECT_DIR" "$@"
)
apply_config_defaults
