#!/bin/bash
api_commands=$(python3 "$(dirname "${BASH_SOURCE[0]}")/../../scripts/lib/public_api.py" --list lifecycle) || exit 1
mapfile -t CLI_LIFECYCLE_COMMANDS <<< "$api_commands"

public_api_error() {
    printf 'Error: public API: %s\n' "$*" >&2
    exit 1
}

validate_lifecycle_mapping() {
    local label=$1 command
    local -n mapping=$2
    for command in "${CLI_LIFECYCLE_COMMANDS[@]}"; do
        [[ -n ${mapping[$command]-} ]] || public_api_error "$label: missing mapping '$command'"
    done
    for command in "${!mapping[@]}"; do
        [[ " ${CLI_LIFECYCLE_COMMANDS[*]} " == *" $command "* ]] || public_api_error "$label: undeclared mapping '$command'"
    done
}

# Contracts select explicit state/recovery assertions and independent required
# operations. Sharing a contract is a claim of equivalent lifecycle behavior.
# Launch uses each row's success/refusal expectation. Standalone cleanup
# cases must succeed, with their distinct retention and removal guarantees.
declare -A LIFECYCLE_COMMAND_CONTRACTS=(
    [up]=launch [stop]=stop [reset]=reset [--clean]=clean
)
declare -A LIFECYCLE_FAULT_SCENARIOS=(
    [up]='false none new-ephemeral resume plain-network home-setup git-relay-new git-relay-existing git-relay-repair git-relay-resume' [stop]='false true' [reset]='false' [--clean]='false true git-relay'
)
# Long sweeps run as several jobs, possibly on different machines. Each piece
# records its own trace and takes one contiguous share of the selected steps;
# the run, or the CI check across shards, verifies that all pieces recorded the
# same operations in order.
declare -A LIFECYCLE_FAULT_PIECES=(
    [up:false]=4 [up:none]=4 [stop:false]=2
)
# A focused sweep skips steps that another sweep also performs and interrupts.
# Each focused scenario names that covering scenario; after a complete run every
# skipped step must appear, in the same order, in the covering scenario's trace.
# A chain ends at a full sweep. "-" marks launch variants that interrupt only
# the steps they add: their other steps run with different arguments than in
# any full sweep. A sweep that skips steps without an entry fails the run.
declare -A LIFECYCLE_FAULT_COVERED_BY=(
    [up:new-ephemeral]=up:none [stop:true]=stop:false [reset:false]=stop:false
    [--clean:true]=--clean:false [--clean:false]=stop:false
    [up:resume]=- [up:plain-network]=- [up:home-setup]=-
    [up:git-relay-new]=- [up:git-relay-existing]=- [up:git-relay-repair]=- [up:git-relay-resume]=- [--clean:git-relay]=-
)

validate_lifecycle_contracts() {
    local command policy scenario covering depth
    local -a policies=()
    local -A seen=() declared=()
    validate_lifecycle_mapping 'lifecycle command contracts' LIFECYCLE_COMMAND_CONTRACTS
    validate_lifecycle_mapping 'lifecycle fault scenarios' LIFECYCLE_FAULT_SCENARIOS
    for command in "${CLI_LIFECYCLE_COMMANDS[@]}"; do
        case "${LIFECYCLE_COMMAND_CONTRACTS[$command]}" in
            launch|stop|reset|clean) ;;
            *) public_api_error "unknown lifecycle contract for '$command'" ;;
        esac
        read -r -a policies <<< "${LIFECYCLE_FAULT_SCENARIOS[$command]}"
        [[ -n "${policies[*]}" ]] || public_api_error "no fault scenarios for '$command'"
        seen=()
        for policy in "${policies[@]}"; do
            [[ "$policy" =~ ^[a-z][a-z-]*$ ]] || public_api_error "invalid fault scenario for '$command'"
            [[ ! -v seen[$policy] ]] || public_api_error "duplicate fault scenario '$command:$policy'"
            seen[$policy]=1
            lifecycle_fault_requirements "$command" "$policy" >/dev/null || public_api_error "missing fault requirements for '$command:$policy'"
            declared[$command:$policy]=1
        done
    done
    for scenario in "${!LIFECYCLE_FAULT_PIECES[@]}"; do
        [[ -v declared[$scenario] ]] || public_api_error "split fault scenario '$scenario' is not declared"
        [[ "${LIFECYCLE_FAULT_PIECES[$scenario]}" =~ ^[2-9]$ ]] || public_api_error "invalid piece count for '$scenario'"
    done
    for scenario in "${!LIFECYCLE_FAULT_COVERED_BY[@]}"; do
        [[ -v declared[$scenario] ]] || public_api_error "focused fault scenario '$scenario' is not declared"
        covering=$scenario
        for ((depth = 0; ; depth++)); do
            covering=${LIFECYCLE_FAULT_COVERED_BY[$covering]}
            if [[ "$covering" = - ]]; then
                ((depth == 0)) || public_api_error "covering scenarios for '$scenario' do not end at a full sweep"
                break
            fi
            [[ -v declared[$covering] ]] || public_api_error "covering scenario for '$scenario' is not declared"
            [[ -v LIFECYCLE_FAULT_COVERED_BY[$covering] ]] || break
            ((depth < ${#LIFECYCLE_FAULT_COVERED_BY[@]})) || public_api_error "covering scenarios for '$scenario' form a cycle"
        done
    done
}

# Number of jobs a fault scenario runs as; unsplit scenarios run as one.
lifecycle_fault_piece_count() {
    printf '%s\n' "${LIFECYCLE_FAULT_PIECES[$1:$2]-1}"
}

# Focused scenarios sweep the steps that distinguish their recovery behavior.
# Keep original trace positions so fault injection still reaches the same call.
# --clean removes containers and networks through the same shared probe and
# removal helpers as stop, so its sweep breaks only its own removals: the home,
# the images and the project state. Relay cleanup also interrupts development
# container removal to check that the registration stays available for retry.
lifecycle_fault_event_applies() {
    local command="$1" policy="$2" event="$3"
    case "${LIFECYCLE_COMMAND_CONTRACTS[$command]}:$policy" in
        launch:git-relay-resume)
            [[ "$event" = resource\ retire || "$event" = resource\ git-quiesce ||
                "$event" = resource\ publish || "$event" = resource\ development-start || "$event" = resource\ proxy-start ||
                "$event" = resource\ start ]]
            ;;
        launch:resume) [[ "$event" = resource\ development-start || "$event" = resource\ proxy-start ]] ;;
        launch:plain-network) [[ "$event" = resource\ plain-network ]] ;;
        launch:git-relay-new|launch:git-relay-existing|launch:git-relay-repair)
            [[ ( "$policy" = git-relay-new && ( "$event" = resource\ publish || "$event" = resource\ start ) ) ||
                "$event" = resource\ git-clone || "$event" = resource\ git-prepare ||
                "$event" = resource\ path-policy-file ||
                "$event" = git\ *\ clone\ * || "$event" = git\ remote\ add\ jailbox\ jailbox::* || "$event" = resource\ relay-directory ||
                "$event" = resource\ development-container || "$event" = resource\ sandbox-local-remote-configuration ]]
            ;;
        clean:git-relay)
            [[ "$event" =~ ^resource\ remove\ container\ jailbox-project-[[:xdigit:]]+$ || "$event" = resource\ git-clean || "$event" = resource\ state-removal ]]
            ;;
        launch:home-setup) [[ "$event" = resource\ setup-recipient || "$event" = ssh\ *jailbox-container*exec* || "$event" = resource\ setup-record-publication ]] ;;
        # From home creation on, the temporary home exists and recovery must
        # delete it, unlike the persistent home of the covering sweep.
        launch:new-ephemeral)
            [[ "$event" = resource\ home-creation-and-ownership || "$event" = resource\ development-container ||
                "$event" = resource\ launch-write-probes || "$event" = resource\ proxy-session-configuration ]]
            ;;
        reset:false)
            [[ "$event" = resource\ remove\ volume\ * || "$event" = resource\ setup-record-removal ||
                "$event" = resource\ ssh-removal ]]
            ;;
        stop:true)
            [[ "$event" = resource\ remove\ volume\ * || "$event" = resource\ ssh-removal ]]
            ;;
        clean:true) [[ "$event" = resource\ remove\ volume\ * ]] ;;
        clean:false)
            [[ "$event" = resource\ remove\ volume\ * || "$event" = resource\ remove\ image\ * || "$event" = resource\ state-removal ]]
            ;;
        *) return 0 ;;
    esac
}

# Independently maintained coverage floors for the healthy fault fixtures.
# These describe operation roles, not a total derived from the current trace.
# Full sweeps include new operations automatically. Removing or replacing a
# required operation needs an explicit review, even if the command still works.
lifecycle_fault_requirements() {
    local command="$1" policy="$2" contract
    local -a requirements=()
    [[ "$command" =~ ^-{0,2}[A-Za-z][A-Za-z0-9-]*$ ]] || return 1
    contract=${LIFECYCLE_COMMAND_CONTRACTS[$command]-}
    case "$contract:$policy" in
        launch:git-relay-resume)
            requirements=(
                'retirement|1|^resource retire$'
                'transfer-drain|1|^resource git-quiesce$'
                'replacement-state|1|^resource publish$'
                'development-start|1|^resource development-start$'
                'forwarding-transport-start|1|^resource start$'
            )
            ;;
        launch:resume)
            requirements=(
                'development-start|1|^resource development-start$'
                'proxy-start|1|^resource proxy-start$'
            )
            ;;
        launch:plain-network)
            requirements=('plain-network|1|^resource plain-network$')
            ;;
        launch:git-relay-new|launch:git-relay-existing|launch:git-relay-repair)
            requirements=(
                'clone-preparation|1|^resource git-clone$'
                'rules-publication|1|^resource path-policy-file$'
                'relay-cache-and-registration|1|^resource git-prepare$'
                'post-registration-launch|1|^resource development-container$'
                'sandbox-local-remote-configuration|1|^resource sandbox-local-remote-configuration$'
            )
            if [[ "$policy" != git-relay-existing ]]; then
                requirements+=('review-remote-creation|1|^git remote add jailbox jailbox::')
            fi
            if [[ "$policy" = git-relay-new ]]; then
                requirements+=(
                    'transport-publication|1|^resource publish$'
                    'forwarding-transport-start|1|^resource start$'
                    'relay-directory|1|^resource relay-directory$'
                    'unpublished-clone|1|^git .* clone .*--no-local'
                )
            fi
            ;;
        clean:git-relay)
            requirements=(
                'development-removal|1|^resource remove container jailbox-project-[[:xdigit:]]+$'
                'review-remote-removal|1|^resource git-clean$'
                'clone-and-cache-removal|1|^resource state-removal$'
            )
            ;;
        launch:home-setup)
            requirements=(
                'setup-recipient|1|^resource setup-recipient$'
                'setup-execution|1|^ssh .*jailbox-container.*exec'
                'setup-record-publication|1|^resource setup-record-publication$'
            )
            ;;
        launch:new-ephemeral)
            requirements=(
                'home-creation-and-ownership|1|^resource home-creation-and-ownership$'
                'development-container|1|^resource development-container$'
                'launch-write-probes|1|^resource launch-write-probes$'
                'proxy-session-configuration|1|^resource proxy-session-configuration$'
            )
            ;;
        launch:false|launch:none)
            requirements=(
                'internal-network|1|^resource internal-network$'
                'external-network|1|^resource external-network$'
                'proxy-container|1|^resource proxy-container$'
                'development-container|1|^resource development-container$'
                'state-directories|1|^resource state-directories$'
                'proxy-filter-permissions|1|^resource proxy-filter-permissions$'
                'proxy-config-permissions|1|^resource proxy-config-permissions$'
                'ssh-allocation|1|^resource ssh-allocation$'
                'ssh-server-directory|1|^resource ssh-server-directory$'
                'ssh-client-key|1|^resource ssh-client-key$'
                'ssh-server-key|1|^resource ssh-server-key$'
                'ssh-authorization|1|^resource ssh-authorization$'
                'ssh-private-permissions|1|^resource ssh-private-permissions$'
                'ssh-public-permissions|1|^resource ssh-public-permissions$'
                'rules-publication|1|^resource path-policy-file$'
                'stored-ssh-port|1|^resource store-ssh-port$'
                'ssh-publication|1|^resource ssh-publication$'
                'ssh-staging-cleanup|1|^resource ssh-staging-cleanup$'
                'launch-write-probes|1|^resource launch-write-probes$'
                'proxy-session-configuration|1|^resource proxy-session-configuration$'
            )
            if [[ "$policy" != false ]]; then
                requirements+=(
                    'home-creation-and-ownership|1|^resource home-creation-and-ownership$'
                )
            fi
            ;;
        stop:true|reset:false)
            requirements=(
                'home-removal|1|^resource remove volume .*-home$'
                'ssh-removal|1|^resource ssh-removal$'
            )
            if [[ "$contract" = reset ]]; then
                requirements+=('setup-record-removal|1|^resource setup-record-removal$')
            fi
            ;;
        clean:true)
            requirements=('home-removal|1|^resource remove volume .*-home$')
            ;;
        stop:false|clean:false)
            requirements=(
                'development-stop|1|^resource stop jailbox-project-[[:xdigit:]]+$'
                'proxy-stop|1|^resource stop .*-proxy$'
                'development-removal|1|^resource remove container jailbox-project-[[:xdigit:]]+$'
                'proxy-removal|1|^resource remove container .*-proxy$'
                'internal-network-removal|1|^resource remove network .*-net-internal$'
                'external-network-removal|1|^resource remove network .*-net-external$'
            )
            if [[ "$contract" = clean ]]; then
                requirements+=(
                    'home-removal|1|^resource remove volume .*-home$'
                    'development-image-removal|1|^resource remove image .*-image$'
                    'proxy-image-removal|1|^resource remove image .*-proxy$'
                    'state-removal|1|^resource state-removal$'
                )
            else
                requirements+=('ssh-removal|1|^resource ssh-removal$')
            fi
            ;;
        *) printf 'Unknown fault coverage scenario: %s:%s\n' "$command" "$policy" >&2; return 1 ;;
    esac
    printf '%s\n' "${requirements[@]}"
}

# Each SSH row runs its own launch refusal and stop recovery. Standalone
# cleanup also covers missing and unusual path types and a directory mode.
lifecycle_row_case_applies() {
    local row="${1%.*}" command="${1##*.}"
    case "$row" in
        ssh-missing|ssh-symlink|ssh-directory|ssh-fifo|ssh-parent-mode) return 0 ;;
        ssh-*)
            [[ "$command" =~ ^-{0,2}[A-Za-z][A-Za-z0-9-]*$ &&
                ${LIFECYCLE_COMMAND_CONTRACTS[$command]-} = launch ]]
            ;;
        *) return 0 ;;
    esac
}

# Each concrete SSH defect still owes refusal, non-mutation, and safe cleanup.
# Once cleanup proves the same retained-home baseline, these representatives
# supply the full relaunch/transport proof. Metadata and key-content defects
# retain separate representatives. Unlisted rows retain comprehensive recovery.
declare -A LIFECYCLE_RECOVERY_REPRESENTATIVES=(
    [ssh-missing]=ssh-mode [ssh-symlink]=ssh-mode [ssh-directory]=ssh-mode
    [ssh-fifo]=ssh-mode [ssh-owner]=ssh-mode [ssh-mode]=ssh-mode
    [ssh-parent-mode]=ssh-mode
    [ssh-server-pair]=ssh-client-pair [ssh-client-pair]=ssh-client-pair
    [ssh-authorized]=ssh-client-pair [ssh-pin]=ssh-client-pair
    [ssh-config]=ssh-client-pair
)

validate_lifecycle_recovery_contracts() {
    local rows key signature representative
    local -A signatures=()
    rows=$(lifecycle_matrix_rows) || return 1
    while IFS='|' read -r key signature; do
        [[ "$key" =~ ^[a-z][a-z0-9-]*$ ]] || { printf 'Invalid recovery row\n' >&2; return 1; }
        [[ ! -v signatures[$key] ]] || { printf 'Duplicate recovery row\n' >&2; return 1; }
        signatures[$key]=$signature
    done <<< "$rows"
    for key in "${!LIFECYCLE_RECOVERY_REPRESENTATIVES[@]}"; do
        [[ "$key" =~ ^[a-z][a-z0-9-]*$ ]] || return 1
        representative=${LIFECYCLE_RECOVERY_REPRESENTATIVES[$key]}
        [[ "$representative" =~ ^[a-z][a-z0-9-]*$ ]] || return 1
        if [[ ! -v signatures[$key] || ! -v signatures[$representative] ||
              ${LIFECYCLE_RECOVERY_REPRESENTATIVES[$representative]-} != "$representative" ]]; then
            printf 'Missing or indirect recovery representative for %s\n' "$key" >&2; return 1
        fi
        # Equivalence concerns the complete independently authored row contract,
        # not a verdict inferred from a production detector.
        if [[ ${signatures[$key]} = "${signatures[$representative]}" &&
              ${signatures[$key]} = 'plain|false|false|refuse|stopped|refuse|stop|keep|stopped' ]]; then
            continue
        else
            printf 'Non-equivalent recovery contract for %s\n' "$key" >&2; return 1
        fi
    done
}

lifecycle_recovery_representative() {
    [[ "$1" =~ ^[a-z][a-z0-9-]*$ ]] || return 1
    printf '%s\n' "${LIFECYCLE_RECOVERY_REPRESENTATIVES[$1]-$1}"
}
