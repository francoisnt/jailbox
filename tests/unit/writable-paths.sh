#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
PROJECT_DIR=$(cd "$fixture" && pwd -P)
REMOTE_PATH=/home/jailbox/project
apply_config_defaults
initialize_dev_image_state
mkdir -p "$PROJECT_DIR/src/policy" "$PROJECT_DIR/build" "$PROJECT_DIR/dir,comma"
printf original > "$PROJECT_DIR/file"
printf 'FROM scratch\n' > "$PROJECT_DIR/src/Containerfile"
mkfifo "$PROJECT_DIR/fifo"
ln -s src "$PROJECT_DIR/link"
rejects() {
    if ("$@") > "$fixture/output" 2>&1; then
        printf 'FAIL: accepted %s\n' "$*" >&2; exit 1
    fi
}
for path in '' /tmp . .. ./src src/../file src/ src//policy src:policy missing fifo link link/policy; do
    rejects check_configured_project_path "$path" WRITABLE_PATHS
done
for paths in 'src src' 'src src/policy' 'src/policy src'; do
    read -r -a WRITABLE_PATHS <<< "$paths"
    validate_project_paths_lexical WRITABLE_PATHS "${WRITABLE_PATHS[@]}"
done
WRITABLE_PATHS=(src build 'dir,comma' file)
READONLY_PATHS=(src/policy)
SELECTED_DEV_CONTAINERFILE_INPUT="$PROJECT_DIR/src/Containerfile"
build_project_mounts
[[ ${#PROJECT_MOUNTS[@]} = 12 ]]
[[ ${PROJECT_MOUNTS[*]} = *"$PROJECT_DIR/dir,comma:$REMOTE_PATH/dir,comma:Z,rw,rprivate"* ]]
for path in src/policy src/policy/child src/Containerfile; do
    [[ "$path" != */child ]] || mkdir "$PROJECT_DIR/$path"
    WRITABLE_PATHS=("$path")
    finalize_project_path_policy
done
WRITABLE_PATHS=(file)
build_project_mounts
rm "$PROJECT_DIR/file"
ln -s src "$PROJECT_DIR/file"
rejects build_project_mounts
rm "$PROJECT_DIR/file"
printf original > "$PROJECT_DIR/file"
# Contained symlinks do not change the target policy.
ln -s ../../build "$PROJECT_DIR/src/policy/build"
WRITABLE_PATHS=(build)
finalize_project_path_policy
[[ ${EFFECTIVE_WRITABLE_PATHS[*]} = build ]]
rm "$PROJECT_DIR/src/policy/build"
# Lexical and physical validation stay engine independent through public validate.
(cd "$PROJECT_DIR" && env JAILBOX_CONFIG_DEV_IMAGE=fixture \
    JAILBOX_CONFIG_WRITABLE_PATHS_0='dir,comma' "$ROOT/src/jailbox" validate)
# Core accepts frontend duplicates and silently protects the config anchor.
frontend_validate() { (cd "$PROJECT_DIR" && "$ROOT/src/jailbox" --config jailbox.conf validate); }
printf 'DEV_IMAGE=fixture\nWRITABLE_PATHS=file,file\n' > "$PROJECT_DIR/jailbox.conf"
frontend_validate
printf 'DEV_IMAGE=fixture\nWRITABLE_PATHS=jailbox.conf\n' > "$PROJECT_DIR/jailbox.conf"
frontend_validate
# Check the exact mount inventory passed to the container validator.
WRITABLE_PATHS=(src file)
finalize_project_path_policy
CONTAINER_NAME=fixture
MANAGED_USER=jailbox
VOLUME_NAME="fixture-home"
SSH_DIR=/state
LOCAL_PORT=50222
compatibility_result() { printf '%s\n' "$@" >> "$fixture/predicates"; }
assert_mount_field() {
    local field=$1 actual=$2 expected=$3
    if [[ "$actual" != "$expected" ]]; then
        printf 'FAIL: %s: expected %q, got %q\n' "$field" "$expected" "$actual" >&2
        exit 1
    fi
}
validate_development_mounts
mapfile -t observed < "$fixture/predicates"
assert_mount_field 'validation mode' "${observed[5]-}" development
assert_mount_field 'project source' "${observed[6]-}" "$PROJECT_DIR"
assert_mount_field 'project root writable with lanes' "${observed[10]-}" false
# The writable src lane contains the selected Containerfile and declared policy.
assert_mount_field 'read-only mount count' "${observed[16]-}" 2
assert_mount_field 'first read-only mount' "${observed[17]-}" src/Containerfile
assert_mount_field 'second read-only mount' "${observed[18]-}" src/policy
assert_mount_field 'first writable mount' "${observed[19]-}" file
assert_mount_field 'second writable mount' "${observed[20]-}" src
assert_mount_field 'total argument count' "${#observed[@]}" 21
# An empty writable-path list keeps the project root writable.
WRITABLE_PATHS=()
finalize_project_path_policy
: > "$fixture/predicates"
validate_development_mounts
mapfile -t observed < "$fixture/predicates"
assert_mount_field 'project root writable without lanes' "${observed[10]-}" true
printf 'PASS: writable path validation, protected precedence, rechecks and exact mount inventory\n'
