#!/bin/bash
# Reconstruction owns exact fixture resources, independently of stop/clean's
# behavior under test. Keep derived images available to Podman's build cache.
reset_fixture() {
    local name
    unset LIFECYCLE_EVENTS LIFECYCLE_FAULT_AT LIFECYCLE_FAULT_MODE LIFECYCLE_FAIL_SSH LIFECYCLE_FAIL_REMOVE
    unset LIFECYCLE_FAIL_HOME_INSPECT
    unset MATRIX_EXPECT_MODE
    unset LIFECYCLE_SETUP_FRAME JAILBOX_CONFIG_HOME_SETUP_SCRIPT JAILBOX_CONFIG_SETUP_INPUT_SCRIPT JAILBOX_CONFIG_HOST_COMMAND_POLICY
    if [[ -d "$STATE/forwarding" ]]; then
        (cd "$PROJECT" && "$ROOT/src/jailbox" stop) >/dev/null || matrix_die 'could not retire forwarding fixture'
    fi
    for name in "$PREFIX" "$PREFIX-proxy"; do
        if exists container "$name"; then podman rm -f "$name" >/dev/null; fi
    done
    for name in "$NETWORK" "$NETWORK-internal" "$NETWORK-external" "$EXTRA"; do
        if exists network "$name"; then podman network rm "$name" >/dev/null; fi
    done
    for name in "$HOME_VOLUME" "$PREFIX-maintenance-home"; do
        if exists volume "$name"; then podman volume rm "$name" >/dev/null; fi
    done
    podman unshare rm -rf -- "$STATE"
    # The worker owns its fixture repository. Reset only the review remote
    # installed by a previous relay row, never the ordinary origin.
    if [[ ${LIFECYCLE_RELAY_FIXTURE:-false} = true ]]; then
        if git -C "$PROJECT" remote | grep -Fxq jailbox; then
            git -C "$PROJECT" remote remove jailbox || matrix_die 'could not reset review fixture'
        fi
    fi
    rm -f -- "$FIXTURE/saved-key"
    export JAILBOX_CONFIG_EPHEMERAL_HOME=false JAILBOX_CONFIG_EGRESS_ALLOW="" JAILBOX_CONFIG_GIT_RELAY=off
    unset JAILBOX_CONFIG_HIDDEN_PATHS_0 JAILBOX_CONFIG_HIDDEN_PATHS_1
    unset JAILBOX_CONFIG_WRITABLE_PATHS_0 JAILBOX_CONFIG_WRITABLE_PATHS_1 JAILBOX_CONFIG_WRITABLE_PATHS_2
    unset JAILBOX_CONFIG_READONLY_PATHS_1
    unset JAILBOX_CONFIG_MEMORY_LIMIT JAILBOX_CONFIG_EGRESS_ALLOW_0 JAILBOX_CONFIG_READONLY_PATHS_0
}
