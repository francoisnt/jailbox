#!/usr/bin/env bash
# Build checkout programs with Podman on the host, or the development image's
# Go toolchain inside jailbox. CI and releases select the local toolchain.
set -euo pipefail

ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)
die() { printf 'Error: %s\n' "$*" >&2; exit 1; }

# The compilation, receipt and publication all share the same targets.
core_platforms=()
container_platforms=()
while IFS= read -r target || [[ -n "$target" ]]; do
    [[ "$target" =~ ^[a-z0-9]+-[a-z0-9]+$ ]] || die 'invalid scripts/release-platforms.txt entry'
    core_platforms+=("$target")
    if [[ "$target" = linux-* ]]; then container_platforms+=("$target"); fi
done < "$ROOT/scripts/release-platforms.txt"
[[ -n "${container_platforms[*]-}" ]] || die 'no Linux targets in scripts/release-platforms.txt'
frontend=cmd/jailbox/_assets
resources=cmd/jailcore/internal/resources/_assets
assets=("$frontend/Containerfile.template" "$resources/Containerfile" "$resources/Containerfile.wrapper" "$resources/tinyproxy.conf")
for target in "${container_platforms[@]}"; do assets+=("$resources/$target"); done
host_programs=(jailcore jailbox)

checkout_platform() {
    local system arch platform
    system=$(uname -s) || return 1
    arch=$(uname -m) || return 1
    case "$system" in
        Linux) system=linux ;;
        Darwin) system=darwin ;;
        *) die 'unsupported platform for jailbox programs' ;;
    esac
    case "$arch" in
        x86_64) arch=amd64 ;;
        aarch64) [[ "$system" = linux ]] && arch=arm64 ;;
    esac
    for platform in "${core_platforms[@]}"; do
        if [[ "$platform" = "$system-$arch" ]]; then
            printf '%s\n' "$platform"
            return
        fi
    done
    die 'unsupported platform for jailbox programs'
}

sha256_stream() {
    local result
    if command -v sha256sum >/dev/null; then
        result=$(sha256sum) || return 1
    else
        result=$(shasum -a 256) || return 1
    fi
    printf '%s\n' "${result%% *}"
}

# The same input inventory drives the fingerprint and the container snapshot.
# Ignore generated binaries and private local environment files.
build_inputs() (
    cd "$1" || return 1
    find cmd internal -path "$frontend" -prune -o -path "$resources" -prune -o -name .git -prune -o -name .env -prune -o -name '.env.*' -prune -o \
        \( -type f -o -type l \) -print0 || return 1
    printf '%s\0' go.mod go.sum Containerfile scripts/build-programs.sh scripts/go-series.sh \
        scripts/release-platforms.txt scripts/lib/render-image.awk versions.env
)

source_fingerprint() (
    local path digest
    cd "$1" || return 1
    {
        printf '%s\0' "$2"
        build_inputs "$1" | LC_ALL=C sort -z | while IFS= read -r -d '' path; do
            if [[ -L "$path" ]]; then
                digest=$(readlink "$path" | sha256_stream) || return 1
                printf 'link\0%s\0%s\0' "$path" "$digest"
            else
                digest=$(sha256_stream < "$path") || return 1
                printf 'file\0%s\0%s\0' "$path" "$digest"
            fi
        done || return 1
    } | sha256_stream
)

# A receipt identifies both the source inputs and the complete output. A
# missing, replaced or non-executable program cannot count as a current build.
checkout_receipt() {
    local fingerprint=$1 directory=$2 path digest
    local source=$3
    local -a programs=("${host_programs[@]}" native/jailbox-container)
    [[ -L "$directory/git-remote-jailbox" && $(readlink "$directory/git-remote-jailbox") = jailcore ]] || return 1
    printf '%s\n' "$fingerprint"
    for path in "${programs[@]}"; do
        [[ -f "$directory/$path" && -x "$directory/$path" && ! -L "$directory/$path" ]] || return 1
        digest=$(sha256_stream < "$directory/$path") || return 1
        printf '%s %s\n' "$digest" "$path"
    done
    for path in "${assets[@]}"; do
        [[ -f "$source/$path" && ! -L "$source/$path" ]] || return 1
        digest=$(sha256_stream < "$source/$path") || return 1
        printf '%s %s\n' "$digest" "$path"
    done
}

# All compilation, including cross-compilation for a macOS host inside the
# Linux build container, uses this one implementation.
compile_programs() (
    local platform=$1 destination=$2 version=$3 check_platforms=$4
    local series installed patch target program
    local -a core_targets=("${core_platforms[@]}")
    command -v go >/dev/null || die 'Go is required in the development image or controlled build environment'
    export CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off
    series=$(bash "$ROOT/scripts/go-series.sh") || return 1
    installed=$(go env GOVERSION) || die 'could not read the Go version'
    patch=${installed#"go$series."}
    [[ "$installed" = "go$series.$patch" && "$patch" =~ ^[0-9]+$ ]] ||
        die "building jailbox requires Go $series.x (found $installed)"

    mkdir -p -- "$destination" || return 1
    destination=$(cd "$destination" && pwd -P) || return 1
    # Keep release and checkout preparation isolated. The Podman source mount
    # stays read-only and no previous generated files enter this copy.
    mkdir "$destination/source" || return 1
    (cd "$ROOT" && build_inputs "$ROOT" | tar -cf - --null -T -) |
        tar -xf - -C "$destination/source" || return 1
    cd "$destination/source" || return 1
    mkdir -p "$resources" "$frontend" || return 1
    cp cmd/jailcore/Containerfile.wrapper cmd/jailcore/tinyproxy/tinyproxy.conf "$resources/" || return 1
    LC_ALL=C awk -v key=BASE_IMAGE_ALPINE -f scripts/lib/render-image.awk \
        versions.env cmd/jailcore/tinyproxy/Containerfile > "$resources/Containerfile" ||
        die 'invalid BASE_IMAGE_ALPINE or proxy Containerfile template'
    LC_ALL=C awk -v key=BASE_IMAGE_DEBIAN -v prefix=docker.io/library/ -f scripts/lib/render-image.awk \
        versions.env cmd/jailbox/Containerfile.template > "$frontend/Containerfile.template" ||
        die 'invalid BASE_IMAGE_DEBIAN or project Containerfile template'
    build() {
        GOOS=${1%-*} GOARCH=${1#*-} go build -mod=readonly -trimpath \
            -ldflags "-X github.com/francoisnt/jailbox/internal/buildversion.Stamp=jailbox-build-version:$version:" -o "$destination/$2" "$3"
    }
    for target in "${container_platforms[@]}"; do
        build "$target" "source/$resources/$target" ./cmd/jailbox-container || return 1
    done
    for program in "${assets[@]}"; do
        [[ -s "$program" && ! -L "$program" ]] || die "missing or empty build input: $program"
    done
    if [[ "$platform" != release && "$check_platforms" = false ]]; then
        core_targets=("$platform")
    fi
    for target in "${core_targets[@]}"; do
        mkdir -p "$destination/core/$target" || return 1
        build "$target" "core/$target/jailcore" ./cmd/jailcore || return 1
        build "$target" "core/$target/jailbox" ./cmd/jailbox || return 1
    done
    if [[ "$platform" != release ]]; then
        mkdir "$destination/native" || return 1
        if [[ "$platform" = linux-* ]]; then
            cp "$resources/$platform" "$destination/native/jailbox-container" || return 1
        else
            build "$platform" native/jailbox-container ./cmd/jailbox-container || return 1
        fi
        for program in "${host_programs[@]}"; do
            mv -- "$destination/core/$platform/$program" "$destination/" || return 1
        done
        rm -rf -- "$destination/core" || return 1
    fi
)

go_build_image() {
    local series image tag
    series=$(bash "$ROOT/scripts/go-series.sh") || return 1
    # The development Containerfile already selects the official Go image.
    # Reuse that reference rather than maintaining a second image pin.
    image=$(awk '
        $1 == "COPY" && $2 ~ /^--from=docker[.]io\/library\/golang:/ &&
            $3 == "/usr/local/go" && $4 == "/usr/local/go" && NF == 4 {
            print substr($2, 8); count++
        }
        END { if (count != 1) exit 1 }
    ' "$ROOT/Containerfile") || die 'could not identify one Go build image in Containerfile'
    tag=${image#docker.io/library/golang:}
    [[ "$tag" = "$series-"* && "$tag" =~ ^[0-9]+\.[0-9]+-[A-Za-z0-9._-]+$ ]] ||
        die 'Go image in Containerfile does not match the Go series in go.mod'
    printf '%s\n' "$image"
}

build_in_container() {
    local platform=$1 stage=$2 fingerprint=$3 image snapshot
    command -v podman >/dev/null || die 'Podman is required to build a checkout on the host (or build inside the jailbox development image)'
    image=$(go_build_image) || return 1
    mkdir -p "$stage/source" "$stage/programs" || return 1
    build_inputs "$ROOT" > "$stage/inputs" || return 1
    # Relabel only the operation-owned copy, never the developer's checkout.
    (cd "$ROOT" && tar -cf - --null -T "$stage/inputs") |
        tar -xf - -C "$stage/source" || return 1
    snapshot=$(source_fingerprint "$stage/source" "$platform") || return 1
    [[ "$snapshot" = "$fingerprint" ]] || die 'checkout changed while preparing the build; retry'
    podman run --rm --userns=keep-id --cap-drop=ALL --security-opt=no-new-privileges \
        -e HOME=/tmp -e GOPATH=/tmp/go -e GOCACHE=/tmp/go-cache \
        -v "$stage/source:/work:ro,Z" -v "$stage/programs:/output:rw,Z" \
        "$image" \
        bash /work/scripts/build-programs.sh --compile "$platform" /output
}

main() (
    local platform output version=dev option
    local local_build=false if_needed=false check_platforms=false
    local stage fingerprint='' current receipt program

    # Standalone test runs need current checkout commands and embedded files.
    # Gate runs already prepared them, so concurrent workers only read them.
    if [[ $# = 2 && ( $1 = --wrapper-tests || $1 = --matrix-core ) ]]; then
        main --local --if-needed || return 1
        cd "$ROOT" || return 1
        if [[ $1 = --wrapper-tests ]]; then
            CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off go test -c -mod=readonly -trimpath -tags jailbox_integration \
                -o "$2" ./cmd/jailcore/internal/resources || return 1
        else
            CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off go build -mod=readonly -trimpath -tags jailbox_matrix \
                -ldflags '-X github.com/francoisnt/jailbox/internal/buildversion.Stamp=jailbox-build-version:dev:' \
                -o "$2" ./cmd/jailcore || return 1
        fi
        return
    fi
    if [[ ${1:-} = --compile && $# = 3 ]]; then
        for platform in "${core_platforms[@]}"; do
            if [[ "$2" = "$platform" ]]; then
                compile_programs "$platform" "$3" dev false
                return
            fi
        done
        die 'invalid checkout build target'
    fi
    if [[ ${1:-} = --release && $# = 3 ]]; then
        platform=release output=$2 version=$3 local_build=true
        [[ "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || die 'invalid release version'
    else
        for option in "$@"; do
            case "$option" in
                --local) local_build=true ;;
                --if-needed) if_needed=true ;;
                --check-platforms) local_build=true check_platforms=true ;;
                *) die 'Usage: scripts/build-programs.sh [--if-needed] [--local|--check-platforms] | --release OUTPUT_DIR VERSION' ;;
            esac
        done
        platform=$(checkout_platform) || return 1
        output="$ROOT/bin"
        # The sandbox has its own Go installation and must never attempt a
        # nested Podman build. CI calls the explicit local build path.
        if [[ -d /run/jailbox-sshd ]]; then local_build=true; fi
        # Bash cannot store NULs. Translate the record separators after sorting.
        local sorted
        if ! sorted=$(printf 'b\0a\0' | LC_ALL=C sort -z 2>/dev/null | tr '\000' ':') ||
            [[ "$sorted" != a:b: ]]; then
            die 'Checkout builds require sort -z. Put a sort that supports NUL-delimited records on PATH or install a jailbox release.'
        fi
        fingerprint=$(source_fingerprint "$ROOT" "$platform") || die 'could not fingerprint the checkout'
        if [[ "$if_needed" = true && "$check_platforms" = false && -f "$output/.build-fingerprint" ]] &&
            current=$(checkout_receipt "$fingerprint" "$output" "$ROOT") &&
            receipt=$(cat "$output/.build-fingerprint") && [[ "$current" = "$receipt" ]]; then
            printf 'Checkout programs are up to date.\n'
            return 0
        fi
    fi

    mkdir -p -- "$output" || return 1
    output=$(cd "$output" && pwd -P) || return 1
    stage=$(mktemp -d "$output/.build.XXXXXX") || return 1
    trap 'rm -rf -- "$stage"' EXIT

    if [[ "$local_build" = true ]]; then
        compile_programs "$platform" "$stage/programs" "$version" "$check_platforms" || return 1
    else
        build_in_container "$platform" "$stage" "$fingerprint" || return 1
    fi
    if [[ "$platform" = release ]]; then
        rm -rf -- "$output/core" || return 1
        mv -- "$stage/programs/core" "$output/core" || return 1
    else
        current=$(source_fingerprint "$ROOT" "$platform") || return 1
        [[ "$current" = "$fingerprint" ]] || die 'checkout changed during the build; retry'
        ln -s jailcore "$stage/programs/git-remote-jailbox" || return 1
        checkout_receipt "$fingerprint" "$stage/programs" "$stage/programs/source" > "$stage/fingerprint" || die 'incomplete checkout build'
        # Invalidate the old receipt before replacing any binaries. Publish
        # the new receipt only after the entire new output is in place.
        rm -f -- "$output/.build-fingerprint" || return 1
        [[ ! -L "$ROOT/$resources" && ! -L "$ROOT/$frontend" ]] || die 'refusing to write through an embedded asset directory link'
        mkdir -p "$ROOT/$resources" "$ROOT/$frontend" "$output/native" || return 1
        for program in "${assets[@]}"; do
            mv -f -- "$stage/programs/source/$program" "$ROOT/${program%/*}/" || return 1
        done
        mv -f -- "$stage/programs/native/jailbox-container" "$output/native/" || return 1
        for program in "${host_programs[@]}" git-remote-jailbox; do
            mv -f -- "$stage/programs/$program" "$output/" || return 1
        done
        mv -f -- "$stage/fingerprint" "$output/.build-fingerprint" || return 1
    fi
)

if [[ "${BASH_SOURCE[0]}" = "$0" ]]; then main "$@"; fi
