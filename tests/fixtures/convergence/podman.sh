#!/bin/bash
set -euo pipefail
state=$CONVERGENCE_ENGINE
# Change permission inputs after the first inspection, before container creation.
if [[ $1 = network && $2 = create || $1 = image && $2 = exists ]]; then
    if [[ -n ${CONVERGENCE_REPLACE_SETUP:-} ]]; then
        printf '# replaced during launch\n' >> "$CONVERGENCE_REPLACE_SETUP"
    fi
fi
log=$CONVERGENCE_LOG
kind=${1:-}; action=${2:-}; name=${3:-}
file="$state/$kind.$name"
image_tag_file() {
    local tag=${1#localhost/}
    printf '%s/image.%s' "$state" "${tag%:latest}"
}

tracks_image_tag() {
    [[ ${CONVERGENCE_TRACK_IMAGE_TAGS:-false} = true && "$1" =~ -(dev|image|proxy)(:latest)?$ ]]
}

case "$kind $action" in
    'network ls'|'volume ls')
        printf '['
        separator=''
        for resource in "$state/$kind."*; do
            [[ -f "$resource" ]] || continue
            printf '%s{"name":"%s"}' "$separator" "${resource##*/"$kind".}"
            separator=,
        done
        printf ']\n'
        ;;
    'image exists')
        if tracks_image_tag "$name"; then
            [[ -f "$(image_tag_file "$name")" ]]
        else
            [[ ${CONVERGENCE_IMAGE_MISSING:-false} != true ]]
        fi
        ;;
    'container exists'|'network exists'|'volume exists') [[ -f "$file" ]] ;;
    'container inspect'|'network inspect'|'volume inspect')
        if [[ " $* " != *' --format '* ]]; then
            shift 2
            exec "$CONVERGENCE_PYTHON" -I -B "$CONVERGENCE_TOOLS/inspect.py" "$kind" "$@"
        fi
        if [[ "$kind" = volume && -n ${CONVERGENCE_VOLUME_INSPECTIONS:-} ]]; then
            printf '%s\n' "$name" >> "$CONVERGENCE_VOLUME_INSPECTIONS"
        fi
        [[ -f "$file" ]] || exit 125
        template=${5:-}
        if [[ ${CONVERGENCE_INSPECT_ERROR:-} == "$kind" ]]; then exit 125; fi
        case "$template" in
            *jailbox.ephemeral-home*) cat "$file" ;;
            '{{.State.Status}}') cat "$file.status" ;;
            '{{.Id}}') cat "$file.id" ;;
            '{{(index .Subnets 0).Subnet}}'|'{{ (index .Subnets 0).Subnet }}') echo 10.240.57.0/24 ;;
            '{{.Mountpoint}}') echo "$state/home" ;;
            '{{json .Mounts}}') printf '[{"Type":"volume","RW":true,"Source":"%s"}]\n' "$state/home" ;;
            *) printf 'unexpected inspect template: %s\n' "$template" >&2; exit 125 ;;
        esac
        ;;
    'image inspect')
        if tracks_image_tag "$name"; then
            image=$(cat "$(image_tag_file "$name")")
        elif [[ "$name" == *-proxy ]]; then
            image=$CONVERGENCE_PROXY_IMAGE
        else
            image=$CONVERGENCE_IMAGE
        fi
        printf '[{"Id":"%s","Architecture":"amd64"}]\n' "$image"
        ;;
    'image tag')
        printf '%s\n' "$*" >> "$log"
        [[ ${CONVERGENCE_FAIL_RESTORE_TAG:-} != "$4" ]] || exit 125
        printf '%s\n' "$name" > "$(image_tag_file "$4")"
        ;;
    'image untag')
        printf '%s\n' "$*" >> "$log"
        tag_file=$(image_tag_file "$4")
        [[ $(cat "$tag_file") = "$name" ]] || exit 125
        rm "$tag_file"
        ;;
    'network create'|'volume create')
        printf '%s\n' "$*" >> "$log"
        if [[ ${CONVERGENCE_FAIL_MUTATION:-} == "$kind:before" ]]; then exit 42; fi
        label="" generation=""
        while (($#)); do
            if [[ "$1" = --label ]]; then
                case "$2" in
                    jailbox.home-generation=*) generation=${2#*=} ;;
                    *) label=${2#*=} ;;
                esac
                shift
            fi
            name=$1; shift
        done
        echo "$label" > "$state/$kind.$name"
        if [[ "$kind" = volume ]]; then printf '%s\n' "$generation" > "$state/home-generation.$name"; fi
        mkdir -p "$state/home"
        if [[ ${CONVERGENCE_FAIL_MUTATION:-} == "$kind:after" ]]; then exit 42; fi
        ;;
    'network rm'|'volume rm'|'image rm')
        printf '%s\n' "$*" >> "$log"
        rm -f "$file"
        [[ "$kind" != volume ]] || rm -f "$state/home-generation.$name"
        [[ "$kind" != network ]] || rm -f "$file.recreated"
        ;;
    *)
        case "$kind" in
            ps)
                if [[ -n ${CONVERGENCE_FOREIGN_NETWORK:-} && "$*" = *"network=$CONVERGENCE_FOREIGN_NETWORK"* ]]; then
                    printf '[{"Names":["foreign-container"],"Networks":["%s"]}]\n' "$CONVERGENCE_FOREIGN_NETWORK"
                else
                    printf '[]\n'
                fi
                ;;
            build)
                printf 'build %s\n' "$*" >> "$log"
                if [[ "$action" = -t ]] && tracks_image_tag "$name"; then
                    image=$CONVERGENCE_IMAGE
                    [[ "$name" != *-proxy ]] || image=$CONVERGENCE_PROXY_IMAGE
                    printf '%s\n' "$image" > "$(image_tag_file "$name")"
                fi
                ;;
            pull) printf 'pull %s\n' "$action" >> "$log" ;;
            unshare) : ;;
            run)
                if [[ "$*" == *--rm* ]]; then
                    printf 'probe\n' >> "$log"
                    [[ " $* " = *' --entrypoint /bin/sh '* || " $* " = *' --entrypoint bash '* ]] || exit 24
                    [[ "$*" != *'for pm in'* ]] || echo apt-get
                    [[ "$*" != *'id -u jailbox; id -g jailbox'* ]] || printf '1000\n1000\n'
                    exit 0
                fi
                printf 'run %s\n' "$*" >> "$log"
                if [[ ${CONVERGENCE_COLLIDE_PORT:-false} = true && " $* " = *' --cidfile '* ]]; then
                    printf 'Error: address already in use\n' >&2
                    exit 125
                fi
                if [[ ${CONVERGENCE_REJECT_MASK:-false} = true && " $* " = *' mask='* ]]; then exit 125; fi
                argv=("$@")
                label=""; receipt=""; name=""
                while (($#)); do
                    case "$1" in
                        --name) name=$2; shift ;;
                        --label) label=${2#*=}; shift ;;
                        --cidfile) receipt=$2; shift ;;
                    esac
                    shift
                done
                file="$state/container.$name"
                printf '%s\0' "${argv[@]}" > "$file.argv"
                echo "$label" > "$file"
                echo running > "$file.status"
                printf '%064d\n' 4 > "$file.id"
                image=$CONVERGENCE_IMAGE
                [[ "$name" != *-proxy ]] || image=$CONVERGENCE_PROXY_IMAGE
                echo "$image" > "$file.image"
                if [[ -n "$receipt" ]]; then
                    cp "$file.id" "$receipt"
                    # Model a safe engine receipt independently of the caller's
                    # umask; cp otherwise inherits the fixture's writable mode.
                    chmod 600 "$receipt"
                fi
                [[ ${CONVERGENCE_FAIL_CREATE:-} != "$name" ]]
                ;;
            start)
                printf 'start %s\n' "$action" >> "$log"
                [[ ${CONVERGENCE_FAIL_START:-} != "$action" ]] || exit 125
                echo running > "$state/container.$action.status"
                ;;
            stop)
                printf 'stop %s\n' "$action" >> "$log"
                echo exited > "$state/container.$action.status"
                ;;
            rm)
                name=${!#}
                printf 'rm %s\n' "$name" >> "$log"
                if [[ -n ${CONVERGENCE_ROLLBACK_FIFO:-} && $action = -f ]]; then
                    printf 'ready\n' > "$CONVERGENCE_ROLLBACK_FIFO.ready"
                    IFS= read -r -t 15 token < "$CONVERGENCE_ROLLBACK_FIFO"
                    [[ $token = release ]] || exit 125
                fi
                [[ ${CONVERGENCE_FAIL_REMOVE:-} != "$name" ]] || exit 125
                rm -f "$state/container.$name" "$state/container.$name."*
                ;;
            exec)
                [[ ${CONVERGENCE_PROXY_FAILURE:-} != true ]] || exit 125
                if [[ "$*" = *route-ok* ]]; then
                    printf 'route-ok\ndenied\n'
                else
                    printf 'HTTP/1.0 403 Forbidden\r\n\r\n'
                fi
                ;;
            *) echo "unexpected engine operation: $*" >&2; exit 125 ;;
        esac
        ;;
esac
