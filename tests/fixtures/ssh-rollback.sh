# shellcheck shell=bash
# Keep the launch and rollback ordering tests independent of a running engine.
jailbox_resource_exists() { podman "$1" exists "$2"; }
core_tool() {
    if [[ "$1 $2" == 'resource rollback-remove' ]]; then
        case "$3" in
            container) podman rm -f "$4" ;;
            *) podman "$3" rm "$4" ;;
        esac
    else
        "$SCRIPT_DIR/libexec/jailbox-core" dev "$@"
    fi
}
