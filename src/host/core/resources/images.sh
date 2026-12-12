# Dev image discovery, validation, and wrapper-image build.

PROJECT_DEV_IMAGE=""
JAILBOX_IMAGE=""
USABLE_SHELL=""
PKG_MANAGER=""
SELECTED_DEV_CONTAINERFILE=""
SELECTED_DEV_CONTAINERFILE_INPUT=""
SELECTED_DEV_BUILD_CONTEXT=""
SELECTED_DEV_IMAGE_ID=""
MANAGED_ID=""

initialize_dev_image_state() {
    PROJECT_DEV_IMAGE="${PROJECT_RESOURCE_PREFIX}-dev"
    JAILBOX_IMAGE="${PROJECT_RESOURCE_PREFIX}-image"
    USABLE_SHELL=""
    PKG_MANAGER=""
    SELECTED_DEV_CONTAINERFILE=""
    SELECTED_DEV_CONTAINERFILE_INPUT=""
    SELECTED_DEV_BUILD_CONTEXT=""
    SELECTED_DEV_IMAGE_ID=""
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
image_tag_id() {
    local status=0 id
    jailbox_resource_exists image "$1" || status=$?
    case "$status" in
        0) ;;
        1) return 0 ;;
        *) return 1 ;;
    esac
    id=$(podman image inspect "$1" --format '{{.Id}}') || return 1
    [[ "$id" =~ ^(sha256:)?[0-9a-f]{64}$ ]] || return 1
    printf '%s\n' "$id"
}

assert_dev_image_state_initialized() {
    [[ -n "$PROJECT_DEV_IMAGE" && -n "$JAILBOX_IMAGE" ]] || \
        die "internal error: development image state is not initialized"
}

# Probes select their own entrypoint and run before jailbox's runtime hardening
# applies. Run them without a network, capabilities, or privilege escalation.
podman_probe() {
    podman run --rm --network=none --cap-drop=ALL --security-opt=no-new-privileges "$@"
}

build_or_select_dev_image() {
    assert_dev_image_state_initialized
    SELECTED_DEV_CONTAINERFILE=""
    SELECTED_DEV_CONTAINERFILE_INPUT=""
    SELECTED_DEV_BUILD_CONTEXT=""
    if [ -n "$DEV_IMAGE" ]; then
        echo "📦 Using dev image: $DEV_IMAGE"
        PROJECT_DEV_IMAGE="$DEV_IMAGE"
        return 0
    fi

    validate_local_build_inputs || return $?
    local display_path
    local -a BUILD_CMD=(podman build -t "$PROJECT_DEV_IMAGE" -f "$SELECTED_DEV_CONTAINERFILE")
    [ -n "$DEV_TARGET_STAGE" ] && BUILD_CMD+=(--target "$DEV_TARGET_STAGE")
    BUILD_CMD+=("$SELECTED_DEV_BUILD_CONTEXT")

    display_path=$(realpath --relative-to="$PROJECT_DIR" "$SELECTED_DEV_CONTAINERFILE" 2>/dev/null || printf '%s' "$SELECTED_DEV_CONTAINERFILE")
    echo "🏗️  Building dev image from $display_path..."
    "${BUILD_CMD[@]}"
}

# Shared local-only launch checks. DEV_IMAGE makes file/context inputs unused.
validate_local_build_inputs() {
    [ -z "$DEV_IMAGE" ] || return 0
    select_dev_containerfile_for_launch || return $?

    local build_context_input context_status
    if [ -n "$DEV_BUILD_CONTEXT" ]; then
        case "$DEV_BUILD_CONTEXT" in
            /*) build_context_input="$DEV_BUILD_CONTEXT" ;;
            *) build_context_input="$PROJECT_DIR/$DEV_BUILD_CONTEXT" ;;
        esac
    else
        build_context_input="$PROJECT_DIR"
    fi
    context_status=0
    SELECTED_DEV_BUILD_CONTEXT=$(classify_trusted_directory "$build_context_input" "build context") || context_status=$?
    [ "$context_status" -eq 0 ] || return "$context_status"
}

# Run the trusted selector for a launch, turning a vanished or unusable
# selection into launch's specific missing-input diagnostic. The digest shares
# this entry point so both reach the same Containerfile by the same order.
select_dev_containerfile_for_launch() {
    local status

    status=0
    discover_dev_containerfile || status=$?
    case "$status" in
        0) return 0 ;;
        1) die "no Containerfile found. Configure DEV_IMAGE or DEV_CONTAINERFILE, or add a Containerfile to the project root." ;;
        2) die "configured Containerfile does not exist: $DEV_CONTAINERFILE" ;;
        *) return "$status" ;;
    esac
}

discover_dev_containerfile() {
    local candidate classified

    if [ -n "$DEV_CONTAINERFILE" ]; then
        case "$DEV_CONTAINERFILE" in
            /*) candidate="$DEV_CONTAINERFILE" ;;
            *) candidate="$PROJECT_DIR/$DEV_CONTAINERFILE" ;;
        esac
        [ -e "$candidate" ] || [ -L "$candidate" ] || return 2
        SELECTED_DEV_CONTAINERFILE_INPUT="$candidate"
        classified=$(classify_trusted_file "$candidate" "Containerfile") || return 3
        SELECTED_DEV_CONTAINERFILE="${classified%%$'\t'*}"
        return 0
    fi

    for candidate in \
        "$PROJECT_DIR/Containerfile" \
        "$PROJECT_DIR/Dockerfile" \
        "$PROJECT_DIR/.devcontainer/Containerfile" \
        "$PROJECT_DIR/.devcontainer/Dockerfile"
    do
        if [ -f "$candidate" ] || [ -L "$candidate" ]; then
            SELECTED_DEV_CONTAINERFILE_INPUT="$candidate"
            classified=$(classify_trusted_file "$candidate" "Containerfile") || return 3
            SELECTED_DEV_CONTAINERFILE="${classified%%$'\t'*}"
            return 0
        fi
    done

    return 1
}

validate_dev_image() {
    echo "🔍 Validating dev image..."

    USABLE_SHELL=""
    if podman_probe --entrypoint /bin/sh "$PROJECT_DEV_IMAGE" -c "exit 0" 2>/dev/null; then
        USABLE_SHELL="/bin/sh"
    elif podman_probe --entrypoint bash "$PROJECT_DEV_IMAGE" -c "exit 0" 2>/dev/null; then
        USABLE_SHELL="bash"
    fi

    if [ -z "$USABLE_SHELL" ]; then
        echo "Error: dev image has no usable shell (tried /bin/sh and bash)." >&2
        echo "Dev image: $PROJECT_DEV_IMAGE"
        echo "This looks like a production or distroless image."
        [ -n "$DEV_TARGET_STAGE" ] && echo "Stage: $DEV_TARGET_STAGE"
        echo "Fix: use DEV_TARGET_STAGE to target a dev stage, or set DEV_IMAGE."
        exit 1
    fi

    # shellcheck disable=SC2016  # Expanded inside the image.
    if ! PKG_MANAGER=$(podman_probe --entrypoint "$USABLE_SHELL" "$PROJECT_DEV_IMAGE" -c \
        'for pm in apt-get apk dnf yum; do command -v "$pm" >/dev/null 2>&1 && echo "$pm" && exit 0; done; exit 1' \
        2>/dev/null) || [ -z "$PKG_MANAGER" ]; then
        echo "Error: dev image has no supported package manager (apt-get, apk, dnf, yum)." >&2
        echo "Dev image: $PROJECT_DEV_IMAGE"
        echo "This looks like a production or distroless image."
        [ -n "$DEV_TARGET_STAGE" ] && echo "Stage: $DEV_TARGET_STAGE"
        echo "Fix: use DEV_TARGET_STAGE to target a dev stage, or set DEV_IMAGE."
        exit 1
    fi

    echo "  Package manager: $PKG_MANAGER"
}

build_jailbox_image() {
    local install_cache_bust
    install_cache_bust=$(jailbox_install_cache_bust) || return 1
    # Resolve once and feed the immutable identity to FROM. A moved local tag
    # must not reuse a wrapper built from the previous base through cached FROM
    # resolution. Missing images may be fetched; automatic refresh is separate.
    local status=0
    podman image exists "$PROJECT_DEV_IMAGE" || status=$?
    case "$status" in
        0) ;;
        1)
            [ -n "$DEV_IMAGE" ] || die "just-built development image '$PROJECT_DEV_IMAGE' is missing"
            podman pull "$PROJECT_DEV_IMAGE" || return 1
            ;;
        *) die "could not inspect development image '$PROJECT_DEV_IMAGE'" ;;
    esac
    SELECTED_DEV_IMAGE_ID=$(podman image inspect "$PROJECT_DEV_IMAGE" --format '{{.Id}}') || return 1
    [ -n "$SELECTED_DEV_IMAGE_ID" ] || die 'development image inspection returned no identity'

    echo "📦 Building jailbox image..."
    if ! build_wrapper_image "$SELECTED_DEV_IMAGE_ID" "$JAILBOX_IMAGE" "$MY_UID" \
        "$install_cache_bust" "$SCRIPT_DIR/container"; then
        {
            echo ""
            echo "Error: jailbox image build failed."
            printf "  Dev image:       %s\n" "$PROJECT_DEV_IMAGE"
            [ -n "$DEV_TARGET_STAGE" ] && printf "  Stage:           %s\n" "$DEV_TARGET_STAGE"
            printf "  Package manager: %s\n" "$PKG_MANAGER"
            echo ""
            echo "Common causes:"
            echo "  - The selected stage is a production or distroless stage"
            echo "  - The wrapper prerequisites cannot be installed in this image"
            echo "Fix: check the selected development target stage (DEV_TARGET_STAGE) or use a supported development image."
        } >&2
        exit 1
    fi
    # The wrapper creates its account after installing distro packages. Resolve
    # its numeric identity with no entrypoint, network, capabilities or mounts.
    local identity
    identity=$(podman_probe --read-only --entrypoint /bin/sh "$JAILBOX_IMAGE" -c \
        'set -e; id -u jailbox; id -g jailbox' && printf '.') || die 'could not resolve managed image identity'
    [[ "$identity" =~ ^([1-9][0-9]{0,4})$'\n'([1-9][0-9]{0,4})$'\n.'$ &&
       "${BASH_REMATCH[1]}" = "${BASH_REMATCH[2]}" ]] || die 'invalid managed image identity'
    MANAGED_ID=${identity%%$'\n'*}
    ((MANAGED_ID <= 60000)) || die 'unsupported managed image identity'
}

# Stage only wrapper inputs, with the helper for the selected image architecture.
# The staging directory belongs to this build, including when Podman fails.
build_wrapper_image() (
    local base_image_id="$1" tag="$2" uid="$3" cache="$4" sources="$5"
    local architecture version program wrapper_stage
    architecture=$(podman image inspect "$base_image_id" --format '{{.Architecture}}') || return 1
    case "$architecture" in
        amd64|arm64) ;;
        *) printf 'Error: unsupported development image architecture: %s (expected amd64 or arm64).\n' "$architecture" >&2; return 1 ;;
    esac
    version=$(jailbox_version) || return 1
    program="$SCRIPT_DIR/libexec/linux-$architecture/jailbox-container"
    require_private_program "$program" || return 1
    wrapper_stage=$(mktemp -d "${TMPDIR:-/tmp}/jailbox-wrapper.XXXXXX") || return 1
    cleanup_wrapper_context() {
        local status=$?
        rm -rf -- "$wrapper_stage" || { ((status != 0)) || status=1; }
        exit "$status"
    }
    trap cleanup_wrapper_context EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    trap 'exit 129' HUP
    cp -p -- "$sources/Containerfile.wrapper" "$sources/setup.sh" "$sources/select-user-id.awk" "$wrapper_stage/" || return 1
    cp -Rp -- "$sources/runtime" "$wrapper_stage/runtime" || return 1
    cp -- "$program" "$wrapper_stage/jailbox-container" || return 1
    podman build -t "$tag" -f "$wrapper_stage/Containerfile.wrapper" --pull=never --arch "$architecture" \
        --build-arg "DEV_IMAGE=$base_image_id" --build-arg "USER_ID=$uid" \
        --build-arg "JAILBOX_INSTALL_CACHE_BUST=$cache" --build-arg "JAILBOX_VERSION=$version" "$wrapper_stage"
)

build_current_proxy_image() {
    if [ -n "${EGRESS_ALLOW[*]-}" ]; then
        podman build -t "$PROXY_IMAGE" -f "$SCRIPT_DIR/container/tinyproxy/Containerfile" "$SCRIPT_DIR/container/tinyproxy"
    fi
}

jailbox_install_cache_bust() (
    cd "$SCRIPT_DIR" || return 1
    # These payloads are streamed by the host, never copied into a built image.
    # -H follows container/ itself when it is a symlink, as in test fixtures.
    find -H container \( -path 'container/checks' -o -path 'container/cmd' -o -path 'container/internal' \) -prune -o -type f -print0 \
        | sort -z \
        | xargs -0 cksum \
        | cksum \
        | cut -d' ' -f1
)
