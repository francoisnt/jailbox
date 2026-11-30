#!/bin/bash
# Model the isolated build invocation with the controlled local Go toolchain.
# Real Podman execution is covered by the runtime gate, not portable fixtures.
set -euo pipefail
[[ "$1" = run ]]
shift
source_dir='' output='' image=''
rm_flag=false keep_id=false cap_drop=false no_privileges=false
while (($#)); do
    case "$1" in
        --rm) rm_flag=true; shift ;;
        --userns=keep-id) keep_id=true; shift ;;
        --cap-drop=ALL) cap_drop=true; shift ;;
        --security-opt=no-new-privileges) no_privileges=true; shift ;;
        -e)
            case "$2" in HOME=/tmp|GOPATH=/tmp/go|GOCACHE=/tmp/go-cache) ;; *) exit 1 ;; esac
            shift 2 ;;
        -v)
            case "$2" in
                *:/work:ro,Z) [[ -z "$source_dir" ]]; source_dir=${2%:/work:ro,Z} ;;
                *:/output:rw,Z) [[ -z "$output" ]]; output=${2%:/output:rw,Z} ;;
                *) exit 1 ;;
            esac
            shift 2 ;;
        docker.io/library/golang:*) image=$1; shift; break ;;
        *) exit 1 ;;
    esac
done
[[ "$rm_flag/$keep_id/$cap_drop/$no_privileges" = true/true/true/true ]]
[[ -n "$source_dir" && -n "$output" && -d "$source_dir" && -d "$output" ]]
[[ "$image" = "${GO_BUILD_EXPECTED_IMAGE:-docker.io/library/golang:$(bash "$source_dir/scripts/go-series.sh")-trixie}" ]]
[[ $# = 5 && "$1" = bash && "$2" = /work/scripts/build-programs.sh && "$3" = --compile && "$5" = /output ]]
if [[ -n ${GO_BUILD_CONTAINER_TRACE:-} ]]; then
    printf '%s\n' "$4" >> "$GO_BUILD_CONTAINER_TRACE"
fi
exec bash "$source_dir/scripts/build-programs.sh" --compile "$4" "$output"
