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

# Cleanup uses immutable project identity, never the image selected at launch.
# Remove the wrapper before its dev-image parent so child images cannot block
# deletion of a project-built dev image.
project_cleanup_images() {
    printf '%s\n' "${PROJECT_RESOURCE_PREFIX}-image" \
        "${PROJECT_RESOURCE_PREFIX}-proxy" "${PROJECT_RESOURCE_PREFIX}-dev"
}

# Return the image ID, or an empty result when this exact local tag is absent.
image_tag_id() { core_tool resource image-tag "$1"; }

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
    core_tool resource image-build "$PROJECT_DIR" "$PROJECT_DEV_IMAGE" "$SELECTED_DEV_CONTAINERFILE" \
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

validate_dev_image() {
    echo "🔍 Validating dev image..."
    PKG_MANAGER=$(core_tool resource image-validate "$PROJECT_DEV_IMAGE" "${DEV_TARGET_STAGE:-}") || return 1
    echo "  Package manager: $PKG_MANAGER"
}

build_jailbox_image() {
    local external=false
    [[ -z "$DEV_IMAGE" ]] || external=true
    core_tool resource image-prepare "$SCRIPT_DIR" "$PROJECT_DEV_IMAGE" "$JAILBOX_IMAGE" \
        "$MY_UID" "$external" "$DEV_TARGET_STAGE" "$PKG_MANAGER" || return 1
    MANAGED_ID=$(core_tool resource image-user "$JAILBOX_IMAGE")
}

build_current_proxy_image() {
    if [[ -n "${EGRESS_ALLOW[*]-}" ]]; then
        core_tool resource image-proxy "$PROXY_IMAGE" "$SCRIPT_DIR/container/tinyproxy"
    fi
}
