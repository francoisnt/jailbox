#!/bin/bash
# Trusted declarations and actual clone mount sources are validated separately;
# publication is independent of clone file types.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"
fixture=$(mktemp -d)
trap 'rm -rf -- "$fixture"' EXIT
fixture=$(cd "$fixture" && pwd -P)
PROJECT_DIR="$fixture/host"
GIT_RELAY_ACTIVE=true GIT_RELAY_DIR="$fixture/relay"
clone="$GIT_RELAY_DIR/clone"
SSH_GENERATION_DIR="$fixture/generation"
mkdir -p "$PROJECT_DIR/open/protected/lane" "$clone/open/protected" "$clone/.git" "$SSH_GENERATION_DIR"
chmod 700 "$SSH_GENERATION_DIR"
chmod 755 "$PROJECT_DIR" "$PROJECT_DIR/open" "$PROJECT_DIR/open/protected" "$PROJECT_DIR/open/protected/lane" "$clone" "$clone/open" "$clone/open/protected" "$clone/.git"
: > "$PROJECT_DIR/open/host-only.conf"
: > "$PROJECT_DIR/open/host-only-ro"
: > "$clone/open/clone-only-ro"
: > "$clone/open/protected/edit"
: > "$clone/clone-only-review"
chmod 644 "$PROJECT_DIR/open/"*conf "$PROJECT_DIR/open/host-only-ro" "$clone/open/clone-only-ro" "$clone/open/protected/edit" "$clone/clone-only-review"
WRITABLE_PATHS=(open open/protected/lane open/protected/unknown)
READONLY_PATHS=(open/protected open/host-only-ro open/clone-only-ro open/neither)
set_config_array REVIEW_REQUIRED_PATHS open/protected/edit clone-only-review review-missing
set_config_array PROTECTION_ANCHORS open/host-only.conf
initialize_dev_image_state
finalize_project_path_policy
normal_policy=$RELAY_POLICY_RECORDS
DEV_IMAGE=fixture
normal_digest=$(config_digest_value launch)
reject_unready_inventory() {
    [[ "$PROJECT_PATH_POLICY_READY" = true && "$PROJECT_MOUNT_INVENTORY_READY" = false ]]
    [[ -z "${EFFECTIVE_READONLY_PATHS[*]-}" && -z "${EFFECTIVE_WRITABLE_PATHS[*]-}" ]]
    local consumer
    for consumer in validate_development_mounts validate_running_development; do
        if "$consumer" > "$fixture/output" 2> "$fixture/diagnostic"; then return 1; fi
        grep -Fq 'project mount inventory has not been established' "$fixture/diagnostic" || return 1
    done
}
reject_unready_inventory
clone_mount_records prepare > /dev/null 2> "$fixture/warnings"
reject_unready_inventory
grep -Fq "'open/neither' is absent from both checkouts" "$fixture/warnings"
[[ -d "$clone/open/protected/lane" ]]
for path in open/host-only.conf open/host-only-ro open/neither open/protected/unknown review-missing; do
    [[ ! -e "$clone/$path" ]]
done
resolve_clone_mounts save
assert_project_mount_inventory_ready
[[ "${EFFECTIVE_READONLY_PATHS[*]}" = 'open/clone-only-ro open/protected' ]]
[[ "${EFFECTIVE_WRITABLE_PATHS[*]}" = '.git clone-only-review open open/protected/edit open/protected/lane' ]]
grep -Fxq $'anchor\topen/host-only.conf' <<< "$normal_policy"
grep -Fxq $'ro\topen/neither' <<< "$normal_policy"
grep -Fxq $'review\treview-missing' <<< "$normal_policy"
validate_ssh_file "$SSH_GENERATION_DIR/project-mounts" 600 file
# A missing source is still protected by name, but attachment uses the mount
# inventory made at the original launch.
: > "$clone/open/neither"
finalize_project_path_policy
reject_unready_inventory
resolve_clone_mounts restore
assert_project_mount_inventory_ready
[[ "${EFFECTIVE_READONLY_PATHS[*]}" = 'open/clone-only-ro open/protected' ]]
LAUNCH_MODE=maintenance
finalize_project_path_policy
reject_unready_inventory
resolve_clone_mounts save
assert_project_mount_inventory_ready
[[ "$PROJECT_ROOT_WRITABLE" = true && -z "${EFFECTIVE_READONLY_PATHS[*]-}" && -z "${EFFECTIVE_WRITABLE_PATHS[*]-}" ]]
[[ "$RELAY_POLICY_RECORDS" = "$normal_policy" ]]
[[ $(config_digest_value launch) != "$normal_digest" ]]
LAUNCH_MODE=normal
if (GIT_RELAY_ACTIVE=false; finalize_project_path_policy) > "$fixture/error" 2>&1; then
    printf 'FAIL: missing explicit host path accepted without relay\n' >&2
    exit 1
fi
grep -q 'path does not exist' "$fixture/error"
printf 'PASS: review mounts, absent paths, launch inventory, and mode-independent publication\n'

# The Bash bridge must not publish partial helper output on failure.
(
    assert_project_mount_inventory_ready
    # shellcheck disable=SC2329 # Inject a failed private helper.
    core_tool() { printf 'root\ttrue\nro\tpartial\n'; return 42; }
    if resolve_clone_mounts save; then
        printf 'FAIL: failed mount helper accepted\n' >&2
        exit 1
    fi
    reject_unready_inventory
)
printf 'PASS: mount bridge invalidates the inventory on helper failure\n'

for bad_mount_records in $'root\tfalse' $'ro\tpath' $'root\ttrue\nroot\ttrue' \
    $'root\ttrue\nunknown\tpath' $'root\ttrue\nro\t'; do
    (
        assert_project_mount_inventory_ready
        # shellcheck disable=SC2329 # Inject malformed successful helper output.
        core_tool() { printf '%s\n' "$bad_mount_records"; }
        if resolve_clone_mounts save > "$fixture/output" 2> "$fixture/error"; then
            printf 'FAIL: malformed clone mount inventory accepted\n' >&2
            exit 1
        fi
        grep -Fxq 'Error: invalid clone mount inventory returned by jailbox-core' "$fixture/error"
        [[ ! -s "$fixture/output" ]]
        reject_unready_inventory
    )
done
printf 'PASS: malformed clone mount inventories provide a diagnostic and remain unready\n'

# A missing host setup filename is relevant only to a shared-project bind,
# never to an established clone mount. Check the validation payload boundary.
(
    apply_config_defaults
    PROJECT_PATH_POLICY_READY=true PROJECT_MOUNT_INVENTORY_READY=true
    PROJECT_ROOT_WRITABLE=true
    EFFECTIVE_READONLY_PATHS=(setup)
    EFFECTIVE_WRITABLE_PATHS=() EFFECTIVE_HIDDEN_PATHS=()
    HOME_SETUP_SCRIPT=setup
    core_tool() {
        [[ "$1" = readiness && "$4" = session ]] || return 99
        printf '%s\n' "${@:7}" > "$fixture/session"
        printf 'ok\n'
    }
    for relay in true false; do
        GIT_RELAY_ACTIVE=$relay
        local_required=2
        [[ "$relay" != false ]] || local_required=1
        validate_development_session full
        printf -v expected '%s\n' full "$REMOTE_PATH" '' true 0 0 "$local_required" / "$REMOTE_PATH/setup"
        [[ $(cat "$fixture/session")$'\n' = "$expected" ]]
    done
)
printf 'PASS: setup mount readiness follows the selected working tree\n'

# Exercise file-policy composition and the real core mount builder together.
# Anchors outside the writable lane inherit the read-only root, unless the
# selected file explicitly allows reviewed edits.
for reviewed in false true; do
    (
        printf 'DEV_IMAGE=fixture\n' > "$PROJECT_DIR/jailbox.conf"
        printf 'DEV_IMAGE=fixture\nWRITABLE_PATHS=open\n' > "$PROJECT_DIR/selected.conf"
        if [[ "$reviewed" = true ]]; then
            printf 'REVIEW_REQUIRED_PATHS=jailbox.conf,selected.conf\n' >> "$PROJECT_DIR/selected.conf"
        fi
        cp "$PROJECT_DIR/jailbox.conf" "$PROJECT_DIR/selected.conf" "$clone/"
        chmod 644 "$PROJECT_DIR/jailbox.conf" "$PROJECT_DIR/selected.conf" "$clone/jailbox.conf" "$clone/selected.conf"

        # shellcheck source=src/host/frontend/file-policy.sh
        source "$ROOT/src/host/frontend/file-policy.sh"
        load_file_policy "$PROJECT_DIR" "$PROJECT_DIR/selected.conf"
        compose_machine_environment
        # Consume only the composed machine configuration, as a core child
        # would, without passing the frontend's private state to the resolver.
        while IFS= read -r name; do unset "$name"; done < <(environment_config_names)
        for entry in "${FRONTEND_ENVIRONMENT[@]}"; do
            if [[ "$entry" = JAILBOX_CONFIG_*=* ]]; then export "${entry?}"; fi
        done
        apply_config_defaults
        load_environment_config
        [[ "${PROTECTION_ANCHORS[*]}" = 'jailbox.conf selected.conf' ]]
        initialize_dev_image_state
        PROJECT_ROOT_WRITABLE=true
        build_project_mounts
        [[ "$PROJECT_ROOT_WRITABLE" = false ]]
        expected_mounts=(-v "$clone/.git:$REMOTE_PATH/.git:Z,rw,rprivate")
        expected_policy=$'root\tfalse\nrw\t.git'
        if [[ "$reviewed" = true ]]; then
            expected_mounts+=(-v "$clone/jailbox.conf:$REMOTE_PATH/jailbox.conf:Z,rw,rprivate")
            expected_policy+=$'\nreview\tjailbox.conf'
        fi
        expected_mounts+=(-v "$clone/open:$REMOTE_PATH/open:Z,rw,rprivate")
        expected_policy+=$'\nrw\topen'
        if [[ "$reviewed" = true ]]; then
            expected_mounts+=(-v "$clone/selected.conf:$REMOTE_PATH/selected.conf:Z,rw,rprivate")
            expected_policy+=$'\nreview\tselected.conf'
        fi
        [[ $(printf '%s\n' "${PROJECT_MOUNTS[@]}") = "$(printf '%s\n' "${expected_mounts[@]}")" ]]
        expected_policy+=$'\nanchor\tjailbox.conf\nanchor\tselected.conf'
        [[ $(LC_ALL=C sort <<< "$RELAY_POLICY_RECORDS") = "$(LC_ALL=C sort <<< "$expected_policy")" ]]
    )
done
printf 'PASS: file-driven config anchors inherit read-only root or allow reviewed edits\n'
