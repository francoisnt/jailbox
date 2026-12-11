#!/bin/bash
# Shared SSH validation payload; only launch mode creates temporary markers.
# Emit fixed result tokens, never path bytes.
set -euo pipefail
mode=$1
project=$2
proxy=$3
project_rw=$4
writable_count=$5
hidden_count=$6
required_readonly_count=$7
shift 7
writable=("${@:1:writable_count}")
shift "$writable_count"
hidden=("${@:1:hidden_count}")
shift "$hidden_count"
reject() { printf '%s\n' "$1"; exit 0; }
if [[ "$mode" = full || "$mode" = launch ]]; then
    managed_uid=$(id -u jailbox) || reject identity
    managed_gid=$(id -g jailbox) || reject identity
    [[ "$managed_uid" != 0 && "$managed_uid" = "$managed_gid" &&
       $(id -u) = "$managed_uid" && $(id -g) = "$managed_gid" ]] || reject identity
    [[ -f /run/jailbox-sshd/authorized_keys ]] || reject authorized-keys
    if [[ "$project_rw" = true ]]; then
        [[ -w "$project" ]] || reject project-write
    fi
    [[ ! -S /var/run/docker.sock && ! -S /run/podman/podman.sock ]] || reject sockets
elif [[ "$mode" != mounts ]]; then
    exit 1
fi
# Read-only observations are shared with attachment. Never touch user files.
# Native file masks expose the null device, not the original inode. Directory
# masks expose an empty read-only tmpfs. Check mount shape and contents without
# probing writes or reading the original host data.
mount_args=()
for ((index=0; index<${#hidden[@]}; index+=2)); do
    mount_args+=("mask-${hidden[index]}" "${hidden[index+1]}")
done
for target in "${writable[@]}"; do mount_args+=(rw "$target"); done
for target in "$@"; do mount_args+=(ro "$target"); done
# A failed reader cannot publish a partial result as evidence.
mounts=$(awk -f /usr/local/lib/jailbox/readonly-mount.awk /proc/self/mountinfo "${mount_args[@]}") || mounts=''
mount_index=0
for ((index=0; index<${#hidden[@]}; index+=2)); do
    kind=${hidden[index]}
    TARGET=${hidden[index+1]}
    [[ "${mounts:mount_index:1}" = 1 ]] || reject hidden-mask
    mount_index=$((mount_index + 1))
    case "$kind" in
        file)
            [[ -c "$TARGET" ]] || reject hidden-mask
            device=$(stat -Lc '%t:%T' -- "$TARGET") || reject hidden-mask
            [[ "$device" = 1:3 ]] || reject hidden-mask ;;
        directory)
            [[ -d "$TARGET" ]] || reject hidden-mask
            contents=$(find "$TARGET" -mindepth 1 -maxdepth 1 -print -quit) || reject hidden-mask
            [[ -z "$contents" ]] || reject hidden-mask ;;
        *) reject hidden-mask ;;
    esac
done
for TARGET in "${writable[@]}"; do
    [[ "${mounts:mount_index:1}" = 1 ]] || reject lane-mount
    mount_index=$((mount_index + 1))
    [[ -w "$TARGET" ]] || reject lane-write
done
index=0
for TARGET in "$@"; do
    # The mount notation's ordering is the same as the argument list above.
    if [[ "${mounts:mount_index:1}" != 1 ]]; then
        [[ "$mode" = full && "$index" -ge "$required_readonly_count" && ! -e "$TARGET" && ! -L "$TARGET" ]] ||
            reject "mount:$index"
    fi
    index=$((index + 1))
    mount_index=$((mount_index + 1))
done
if [[ "$mode" = full || "$mode" = launch ]]; then
    awk -f "/usr/local/lib/jailbox/process-hardening.awk" /proc/1/status || reject hardening
    if [[ -n "$proxy" ]]; then
        for name in HTTP_PROXY HTTPS_PROXY http_proxy https_proxy; do
            [[ ${!name-} = "$proxy" ]] || reject proxy-env
        done
        [[ ${NO_PROXY-} = localhost,127.0.0.1 && ${no_proxy-} = localhost,127.0.0.1 ]] || reject proxy-env
        awk 'NR > 1 && $2 == "00000000" { bad = 1 } END { exit bad }' /proc/net/route || reject direct-route
        if [[ -e /proc/net/ipv6_route ]]; then
            awk '$1 == "00000000000000000000000000000000" && $2 == "00" && $10 != "lo" { bad = 1 } END { exit bad }' /proc/net/ipv6_route || reject direct-route
        fi
    fi
fi
if [[ "$mode" = launch ]]; then
    # mktemp atomically creates a fresh marker; the trap owns only that marker.
    marker=''
    cleanup_marker() {
        [[ -z "$marker" ]] || rm -f -- "$marker"
    }
    trap cleanup_marker EXIT
    trap 'exit 1' HUP INT TERM
    for target in "${writable[@]}"; do
        [[ -d "$target" ]] || continue
        marker=$(mktemp "$target/.jailbox-write.XXXXXXXXXXXX") || reject lane-write
        rm -- "$marker" || reject probe-cleanup
        marker=''
    done
fi
printf 'ok\n'
