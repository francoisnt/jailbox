# checks — host

die() {
    echo "Error: $*" >&2
    exit 1
}

require_command() {
    command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

host_preflight() {
    require_command podman || return 1
    require_command cksum || return 1
    require_command ssh || return 1
    require_command ssh-keygen || return 1
    require_host_realpath || return 1
    require_host_sort || return 1
}
