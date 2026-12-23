#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
mkdir -p "$tmp/tree/scripts" "$tmp/tree/src" "$tmp/bin"
cp "$ROOT/scripts/build-programs.sh" "$ROOT/scripts/go-series.sh" "$tmp/tree/scripts/"
cp "$ROOT/scripts/gen-public-api.sh" "$tmp/tree/scripts/"
mkdir -p "$tmp/tree/src/host/frontend/cmd/jailbox" "$tmp/tree/src/internal"
cp -R "$ROOT/src/internal/configapi" "$tmp/tree/src/internal/"
cp "$ROOT/src/host/frontend/cmd/jailbox/api_generated.go" "$tmp/tree/src/host/frontend/cmd/jailbox/"
cp "$ROOT/src/host/api-support.sh" "$tmp/tree/src/host/"
cp "$ROOT/src/public-api.sh" "$ROOT/src/go.mod" "$tmp/tree/src/"
cp "$ROOT/Containerfile" "$tmp/tree/"
cp "$ROOT/tests/fixtures/go-build-command.sh" "$tmp/bin/go"
cp "$ROOT/tests/fixtures/go-build-podman.sh" "$tmp/bin/podman"
chmod 755 "$tmp/bin/go" "$tmp/bin/podman"
printf 'original' > "$tmp/tree/src/input with space"
cp -p "$tmp/tree/src/input with space" "$tmp/source-time"
export PATH="$tmp/bin:$PATH" GO_BUILD_TRACE="$tmp/trace" GO_BUILD_MARKER=initial GO_BUILD_CONTAINER_TRACE="$tmp/container-trace"
GO_BUILD_SERIES=$(bash "$ROOT/scripts/go-series.sh")
export GO_BUILD_SERIES
case "$(uname -s)/$(uname -m)" in
    Linux/x86_64) native=linux-amd64 ;;
    Linux/aarch64|Linux/arm64) native=linux-arm64 ;;
    Darwin/x86_64) native=darwin-amd64 ;;
    Darwin/arm64) native=darwin-arm64 ;;
    *) exit 1 ;;
esac

build="$tmp/tree/scripts/build-programs.sh"
output="$tmp/tree/src/libexec"
expected_builds() {
    local target
    printf '%s ./container/cmd/jailbox-container\n' linux-amd64 linux-arm64
    for target in "$@"; do
        printf '%s ./host/core/cmd/jailbox-core\n' "$target"
        printf '%s ./host/frontend/cmd/jailbox\n' "$target"
    done
    if [[ "$native" = darwin-* ]]; then
        printf '%s ./container/cmd/jailbox-container\n' "$native"
    fi
}
assert_checkout_layout() {
    local marker=${1:-initial}
    [[ $(cat "$output/jailbox-core") = "$native ./host/core/cmd/jailbox-core $marker" ]]
    [[ $(cat "$output/jailbox") = "$native ./host/frontend/cmd/jailbox $marker" ]]
    [[ $(cat "$output/native/jailbox-container") = "$native ./container/cmd/jailbox-container $marker" ]]
    [[ -x "$output/linux-amd64/jailbox-container" && -x "$output/linux-arm64/jailbox-container" ]]
    [[ ! -e "$output/core" && -f "$output/.build-fingerprint" ]]
    if compgen -G "$output/.build.*" >/dev/null; then return 1; fi
}

# Ordinary checkout builds still build only their native core target.
bash "$build" --local
expected_builds "$native" > "$tmp/expected"
cmp "$tmp/trace" "$tmp/expected"
assert_checkout_layout

# Development checks build every supported core exactly once, publishing
# only the normal checkout binaries.
: > "$GO_BUILD_TRACE"
bash "$build" --check-platforms
expected_builds linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 > "$tmp/expected"
cmp "$tmp/trace" "$tmp/expected"
assert_checkout_layout

# A failure on a non-native core must not replace any existing binary.
cp -R "$output" "$tmp/before"
failure=darwin-amd64
[[ "$native" != "$failure" ]] || failure=linux-amd64
if GO_BUILD_FAIL_TARGET="$failure" GO_BUILD_MARKER=changed bash "$build" --check-platforms; then
    exit 1
fi
diff -r "$tmp/before" "$output"

# A valid receipt avoids both a compiler and a container, even on a host.
: > "$GO_BUILD_TRACE"
GO_BUILD_FAIL_TARGET="$native" bash "$build" --if-needed
[[ ! -s "$GO_BUILD_TRACE" && ! -e "$GO_BUILD_CONTAINER_TRACE" ]]

# A content edit with the original timestamp invalidates the receipt.
printf 'modified' > "$tmp/tree/src/input with space"
touch -r "$tmp/source-time" "$tmp/tree/src/input with space"
GO_BUILD_MARKER=changed bash "$build" --local --if-needed
assert_checkout_layout changed
: > "$GO_BUILD_TRACE"
bash "$build" --local --if-needed
[[ ! -s "$GO_BUILD_TRACE" ]]

# Missing or replaced artifacts must rebuild even if the sources match.
rm "$output/linux-arm64/jailbox-container"
bash "$build" --local --if-needed
assert_checkout_layout
printf 'replacement' > "$output/jailbox-core"
bash "$build" --local --if-needed
assert_checkout_layout
rm "$output/.build-fingerprint"
bash "$build" --local --if-needed
assert_checkout_layout

# Failure leaves a complete older build intact, but does not certify the
# newly changed checkout. A successful retry publishes a new receipt.
cp -R "$output" "$tmp/old-build"
printf 'new input' > "$tmp/tree/src/another-input"
if GO_BUILD_FAIL_TARGET="$native" bash "$build" --local --if-needed; then exit 1; fi
diff -r "$tmp/old-build" "$output"
GO_BUILD_MARKER=retry bash "$build" --local --if-needed
assert_checkout_layout retry

# Build-script changes are inputs too. A failure during publication must
# invalidate the receipt, so the next install cannot reuse a mixed output.
printf '\n# fixture build revision\n' >> "$build"
mkdir "$tmp/publish-failure"
cat > "$tmp/publish-failure/mv" <<'SH'
#!/bin/bash
if [[ "$1" = -f && "$*" = *jailbox-core* ]]; then exit 42; fi
exec /bin/mv "$@"
SH
chmod 755 "$tmp/publish-failure/mv"
if PATH="$tmp/publish-failure:$PATH" GO_BUILD_MARKER=partial bash "$build" --local --if-needed; then exit 1; fi
[[ ! -e "$output/.build-fingerprint" ]]
bash "$build" --local --if-needed
assert_checkout_layout

# The container branch shares the same compiler and selects the host target,
# not the Linux machine running Podman. Exercise the invocation with a
# Podman double even when this test itself runs inside jailbox.
(
    # shellcheck source=scripts/build-programs.sh
    source "$build"
    stage="$tmp/container-stage"
    mkdir "$stage"
    fingerprint=$(source_fingerprint "$ROOT" darwin-arm64)
    build_in_container darwin-arm64 "$stage" "$fingerprint"
    [[ $(cat "$stage/programs/jailbox-core") = 'darwin-arm64 ./host/core/cmd/jailbox-core initial' ]]
    [[ $(cat "$stage/programs/jailbox") = 'darwin-arm64 ./host/frontend/cmd/jailbox initial' ]]
    [[ $(cat "$stage/programs/native/jailbox-container") = 'darwin-arm64 ./container/cmd/jailbox-container initial' ]]
    [[ -x "$stage/programs/linux-amd64/jailbox-container" && -x "$stage/programs/linux-arm64/jailbox-container" ]]
    [[ ! -e "$stage/source/src/libexec" ]]
)
grep -Fxq darwin-arm64 "$GO_BUILD_CONTAINER_TRACE"

# A development image variant change must be inherited by the builder,
# while a conflicting Go series is refused before a container starts.
cp "$tmp/tree/Containerfile" "$tmp/original-containerfile"
(
    # shellcheck source=scripts/build-programs.sh
    source "$build"
    sed "s/golang:$GO_BUILD_SERIES-trixie/golang:$GO_BUILD_SERIES-bookworm/" "$ROOT/Containerfile" > "$tmp/changed-image"
    cp "$tmp/changed-image" "$ROOT/Containerfile"
    [[ $(go_build_image) = "docker.io/library/golang:$GO_BUILD_SERIES-bookworm" ]]
    stage="$tmp/variant-stage"
    mkdir "$stage"
    fingerprint=$(source_fingerprint "$ROOT" darwin-arm64)
    GO_BUILD_EXPECTED_IMAGE="docker.io/library/golang:$GO_BUILD_SERIES-bookworm" \
        build_in_container darwin-arm64 "$stage" "$fingerprint"
    sed "s/golang:$GO_BUILD_SERIES-bookworm/golang:1.0-bookworm/" "$ROOT/Containerfile" > "$tmp/stale-image"
    cp "$tmp/stale-image" "$ROOT/Containerfile"
    if (go_build_image) > "$tmp/image-error" 2>&1; then exit 1; fi
    grep -Fq 'does not match the Go series' "$tmp/image-error"
)
cp "$tmp/original-containerfile" "$tmp/tree/Containerfile"

# The default path is the local image inside jailbox, otherwise the
# container builder, even if a compatible Go executable is on PATH.
: > "$GO_BUILD_CONTAINER_TRACE"
bash "$build"
assert_checkout_layout
if [[ -d /run/jailbox-sshd ]]; then
    [[ ! -s "$GO_BUILD_CONTAINER_TRACE" ]]
else
    grep -Fxq "$native" "$GO_BUILD_CONTAINER_TRACE"
fi
printf 'PASS: checkout build targets, fingerprints, container dispatch and failed-build preservation\n'
