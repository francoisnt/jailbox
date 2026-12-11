#!/bin/bash
# Relay publication declarations are independent of clone paths and types.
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
[[ "$PROJECT_ROOT_WRITABLE" = true && -z "${EFFECTIVE_READONLY_PATHS[*]-}${EFFECTIVE_WRITABLE_PATHS[*]-}" ]]
grep -Fxq $'anchor\topen/host-only.conf' <<< "$RELAY_POLICY_RECORDS"
grep -Fxq $'ro\topen/neither' <<< "$RELAY_POLICY_RECORDS"
grep -Fxq $'review\treview-missing' <<< "$RELAY_POLICY_RECORDS"
[[ ! -e "$clone/open/protected/lane" ]]
if (GIT_RELAY_ACTIVE=false; finalize_project_path_policy) > "$fixture/error" 2>&1; then
    printf 'FAIL: missing explicit host path accepted without relay\n' >&2
    exit 1
fi
grep -q 'path does not exist' "$fixture/error"
printf 'PASS: single clone mount and publication declarations for absent paths\n'

# The policy file and diagnostics use the trusted declarations and recorded
# launch metadata even when the clone contains a different file.
(
    CONFIG_DIGEST=$(printf '%064d' 1)
    CONFIG_DIGEST_LABEL_ARGS=(--label fixture)
    GIT_RELAY=hold RELAY_LAUNCH_COMMIT=$(printf '%040d' 2)
    publish_runtime_path_policy 2> "$fixture/warnings"
    rulefile="$SSH_GENERATION_DIR/path-policy/path-policy.txt"
    validate_ssh_file "$rulefile" 444 file
    grep -Fxq "Configuration digest: $CONFIG_DIGEST" "$rulefile"
    grep -Fxq "Host commit: $RELAY_LAUNCH_COMMIT" "$rulefile"
    grep -Fxq $'ro\topen/neither' "$rulefile"
    grep -Fq '"open/neither" is absent from both checkouts' "$fixture/warnings"
    if publish_runtime_path_policy >/dev/null 2>&1; then
        printf 'FAIL: overwrote the rules of a published launch\n' >&2
        exit 1
    fi
)
printf 'PASS: launch rule file, metadata, and absent path warning\n'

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
        [[ "$PROJECT_ROOT_WRITABLE" = true && -z "${PROJECT_MOUNTS[*]-}" ]]
        expected_policy=$'root\tfalse\nrw\t.git'
        if [[ "$reviewed" = true ]]; then
            expected_policy+=$'\nreview\tjailbox.conf'
        fi
        expected_policy+=$'\nrw\topen'
        if [[ "$reviewed" = true ]]; then
            expected_policy+=$'\nreview\tselected.conf'
        fi
        expected_policy+=$'\nanchor\tjailbox.conf\nanchor\tselected.conf'
        [[ $(LC_ALL=C sort <<< "$RELAY_POLICY_RECORDS") = "$(LC_ALL=C sort <<< "$expected_policy")" ]]
    )
done
printf 'PASS: file-driven config anchors inherit read-only root or allow reviewed edits\n'
