#!/bin/bash
# Sourced by the real-engine matrix. Fault points are discovered from a healthy
# command's persistent operations; expectations below come from lifecycle
# contracts. These are selected operation boundaries, not every internal write.

fault_baseline() {
    local command="$1" policy="$2" contract
    contract=${LIFECYCLE_COMMAND_CONTRACTS[$command]-}
    case "$contract:$policy" in
        launch:maintenance)
            construct absent egress none false
            prepare_relay_fault_fixture
            export JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=setup-input.sh
            export JAILBOX_CONFIG_READONLY_PATHS_0=relay-baseline JAILBOX_CONFIG_WRITABLE_PATHS_0=maintenance-work
            export JAILBOX_CONFIG_HIDDEN_PATHS_0=maintenance-hidden
            mkdir -p "$PROJECT/maintenance-work" "$PROJECT/maintenance-hidden"
            chmod 755 "$PROJECT/maintenance-work" "$PROJECT/maintenance-hidden"
            printf private > "$PROJECT/maintenance-hidden/secret"
            chmod 644 "$PROJECT/maintenance-hidden/secret"
            # shellcheck disable=SC2016 # Expanded by the sandbox setup script.
            printf '%s\n' '#!/bin/sh' 'test "$PWD" = /home/jailbox/project || exit 1' 'test "$(cat)" = "$JAILBOX_MODE" || exit 1' 'printf "%s" "$JAILBOX_MODE" >> "$HOME/setup-marker"' > "$PROJECT/setup-home.sh"
            # shellcheck disable=SC2016 # Expanded by the host provider.
            printf '%s\n' '#!/bin/sh' 'printf "%s" "$JAILBOX_MODE"' > "$PROJECT/setup-input.sh"
            chmod 755 "$PROJECT/setup-home.sh" "$PROJECT/setup-input.sh"
            expect_success up
            seed_home
            cp "$STATE/home-setup-complete" "$LOG/$CASE_KEY/normal-home-receipt"
            expect_success stop
            export MATRIX_EXPECT_MODE=maintenance
            export LIFECYCLE_SETUP_FRAME
            LIFECYCLE_SETUP_FRAME=$(printf 'env\0JAILBOX_MODE=maintenance\0/run/jailbox-sshd/home-setup\0' | base64 | tr -d '\n')
            ;;
        launch:git-relay-resume)
            construct absent egress none false
            prepare_relay_fault_fixture
            expect_success up
            assert_relay_ready
            seed_home
            printf retained > "$STATE/git-relay/clone/unpublished-marker"
            podman stop "$PREFIX" >/dev/null
            ;;
        launch:resume)
            construct stopped-egress egress false false
            ;;
        launch:plain-network)
            construct home-false-false plain false false
            ;;
        launch:none)
            construct absent egress none false
            ;;
        launch:new-ephemeral)
            construct absent egress none true
            ;;
        launch:host-forwarding)
            construct absent plain none true
            export JAILBOX_CONFIG_HOST_COMMAND_POLICY=host-policy
            printf '[hostname]\nallow\nlog all\n' > "$PROJECT/host-policy"
            chmod 644 "$PROJECT/host-policy"
            mkdir -p "$STATE"
            chmod 700 "$STATE"
            printf '%s\n' 'timestamp,cwd,command,match' '2026-01-01T00:00:00Z,,hostname,matched' > "$STATE/policy-matches.csv"
            chmod 600 "$STATE/policy-matches.csv"
            ;;
        launch:git-relay-new|launch:git-relay-existing|launch:git-relay-repair|clean:git-relay)
            construct absent egress none true
            prepare_relay_fault_fixture
            if [[ "$policy" != git-relay-new ]]; then
                expect_success up
                assert_relay_ready
                if [[ "$contract" = launch ]]; then
                    expect_success stop
                    printf retained > "$STATE/git-relay/clone/unpublished-marker"
                    if [[ "$policy" = git-relay-repair ]]; then
                        # Existing clone, but the user removed its previous
                        # registration. A failed launch must undo only the
                        # new registration and preserve the clone.
                        git -C "$PROJECT" remote remove jailbox
                        rm -- "$STATE/git-relay/review-registration"
                    fi
                fi
            fi
            ;;
        launch:home-setup)
            construct absent plain none true
            export JAILBOX_CONFIG_HOME_SETUP_SCRIPT=setup-home.sh LIFECYCLE_SETUP_FRAME
            LIFECYCLE_SETUP_FRAME=$(printf 'env\0JAILBOX_MODE=normal\0/run/jailbox-sshd/home-setup\0' | base64 | tr -d '\n')
            # shellcheck disable=SC2016 # The setup script uses its remote home.
            printf '%s\n' '#!/bin/sh' 'printf initialized > "$HOME/setup-marker"' > "$PROJECT/setup-home.sh"
            chmod 755 "$PROJECT/setup-home.sh"
            ;;
        launch:false)
            construct home-false-false egress false false
            mkdir -p "$PROJECT/writable-lane/protected/generated"
            chmod 755 "$PROJECT/writable-lane" "$PROJECT/writable-lane/protected" "$PROJECT/writable-lane/protected/generated"
            export JAILBOX_CONFIG_WRITABLE_PATHS_0=writable-lane
            export JAILBOX_CONFIG_READONLY_PATHS_0=writable-lane/protected
            export JAILBOX_CONFIG_WRITABLE_PATHS_1=writable-lane/protected/generated
            ;;
        stop:false|stop:true|clean:false|clean:true)
            construct running egress "$policy" "$policy"
            ;;
        *) matrix_die "No starting state defined for $command:$policy" ;;
    esac
    # Both fresh-home and retained-home creation failures carry native masks.
    # Resume fixtures keep the policy already recorded on their containers.
    case "$contract:$policy" in
        launch:false|launch:none|launch:new-ephemeral|launch:plain-network)
            mkdir -p "$PROJECT/writable-lane/hidden"
            printf secret > "$PROJECT/writable-lane/hidden/data"
            chmod 755 "$PROJECT/writable-lane" "$PROJECT/writable-lane/hidden"
            chmod 644 "$PROJECT/writable-lane/hidden/data"
            export JAILBOX_CONFIG_HIDDEN_PATHS_0=writable-lane/hidden
            ;;
    esac
}

# An independent inventory oracle for dynamically constructed interruption
# rows. This reads the fixture engine directly, never jailbox's status output.
fault_inventory() {
    local name kind present=false
    local -a names=()
    if exists container "$PREFIX" &&
        [[ $(podman container inspect "$PREFIX" --format '{{.State.Running}}') = true ]]; then
        printf 'running\n'; return
    fi
    for kind in container network volume; do
        case "$kind" in
            container) names=("$PREFIX" "$PREFIX-proxy") ;;
            network) names=("$NETWORK" "$NETWORK-internal" "$NETWORK-external") ;;
            volume) names=("$HOME_VOLUME" "$PREFIX-maintenance-home") ;;
        esac
        for name in "${names[@]}"; do
            if exists "$kind" "$name"; then present=true; fi
        done
    done
    if [[ "$present" = true ]]; then printf 'stopped\n'; else printf 'absent\n'; fi
}

assert_partial_cleanup() {
    local policy="$1" command="$2" name contract
    contract=${LIFECYCLE_COMMAND_CONTRACTS[$command]}
    if exists container "$PREFIX"; then
        [[ -f "$GENERATION/key" && -f "$GENERATION/container-id" ]] || matrix_die 'cleanup removed authentication before development container'
        require_present volume "$HOME_VOLUME"
        require_present network "$NETWORK-internal"
    fi
    if exists container "$PREFIX-proxy"; then
        require_present network "$NETWORK-internal"
        require_present network "$NETWORK-external"
        require_present volume "$HOME_VOLUME" # Home follows both containers.
    fi
    if ! exists volume "$HOME_VOLUME"; then
        for name in "$NETWORK" "$NETWORK-internal" "$NETWORK-external"; do require_absent network "$name"; done
    elif [[ "$policy" = false ]]; then
        assert_marker keep
    fi
    if [[ "$contract" = stop && "$policy" = false ]]; then require_present volume "$HOME_VOLUME"; fi
}

interrupt_at_barrier() {
    local command="$1" ready token log_fd log_pid
    export LIFECYCLE_READY="$FIXTURE/ready" LIFECYCLE_RELEASE="$FIXTURE/release"
    rm -f "$LIFECYCLE_READY" "$LIFECYCLE_RELEASE"
    mkfifo "$LIFECYCLE_READY" "$LIFECYCLE_RELEASE"
    # Opening read/write prevents FIFO open itself from being an unbounded wait.
    exec {ready}<> "$LIFECYCLE_READY"
    lifecycle_command_log_begin cli "$command" || matrix_die 'could not prepare interrupted command log'
    exec {log_fd}> >(test_timestamp_stream > "$LIFECYCLE_COMMAND_LOG")
    log_pid=$!
    ledger_start_worker cli_exec "$command" >&"$log_fd" 2>&1 {log_fd}>&- || matrix_die 'could not register interrupted command'
    exec {log_fd}>&-
    ACTIVE_PID="$LEDGER_WORKER_PID"
    if ! IFS= read -r -t 60 token <&"$ready"; then
        kill -KILL -- "-$ACTIVE_PID" 2>/dev/null || true
        wait "$ACTIVE_PID" 2>/dev/null || true
        ACTIVE_PID=""
        matrix_die 'mutation barrier was not reached'
    fi
    [[ "$token" = ready ]] || matrix_die 'invalid barrier notification'
    # Kill the whole isolated command group, including preparation subshells
    # and the paused wrapper. No orphan child can mutate after the snapshot.
    kill -KILL -- "-$ACTIVE_PID"
    wait "$ACTIVE_PID" 2>/dev/null || true
    ACTIVE_PID=""
    wait "$log_pid" || matrix_die 'could not finish interrupted command log'
    cp -- "$LIFECYCLE_COMMAND_LOG" "$LOG/$CASE_KEY/command" || matrix_die 'could not publish interrupted command log'
    printf '%s\texit=137\n' "${LIFECYCLE_COMMAND_LOG#"$LOG/"}" >> "$LOG/command-index.tsv"
    exec {ready}>&-
}

run_mutation_faults() {
    local command="$1" policy="$2" piece="${3:-1}" pieces="${4:-1}" suffix=""
    local point fault result inventory recovery retained trace contract cases interruption
    local dev_id proxy_id home_preexisting
    local -a interruptions=()
    # recovery holds the actual CLI command to execute, not a contract name.
    validate_lifecycle_contracts
    contract=${LIFECYCLE_COMMAND_CONTRACTS[$command]}
    if [[ "$pieces" != 1 ]]; then suffix=".p$piece"; fi
    # New-home and pre-existing-home launches exercise distinct rollback
    # ownership. Cleanup exercises stored persistent and ephemeral policy.
    matrix_case_begin "trace.$command.$policy$suffix"
    trace="$LOG/$CASE_KEY/events"
    fault_baseline "$command" "$policy"
    if [[ "$policy" = git-relay-resume ]]; then
        dev_id=$(podman container inspect "$PREFIX" --format '{{.Id}}')
    fi
    export LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live"
    : > "$LIFECYCLE_EVENTS"
    expect_success "$command"
    if [[ "$policy" = home-setup ]]; then assert_setup_marker; fi
    if [[ "$policy" = maintenance ]]; then assert_maintenance_ready; fi
    if [[ "$policy" = host-forwarding ]]; then assert_forwarding_ready; fi
    if [[ "$policy" = git-relay* ]]; then
        if [[ "$contract" = launch ]]; then
            assert_relay_ready
            if [[ "$policy" != git-relay-new ]]; then assert_relay_retained; fi
        else
            assert_relay_absent
        fi
    fi
    if [[ "$policy" = git-relay-resume ]]; then
        [[ $(podman container inspect "$PREFIX" --format '{{.Id}}') = "$dev_id" ]] || matrix_die 'resume replaced development container'
        assert_resumed_relay
    fi
    cp "$LIFECYCLE_EVENTS" "$trace"
    unset LIFECYCLE_EVENTS
    if [[ "$policy" = maintenance ]]; then
        # A second launch must reuse the temporary home; the normal command
        # must not attach to it. Recovery ignores invalid configuration.
        expect_success up-maintain
        if lifecycle_capture cli up; then matrix_die 'normal launch reused maintenance'; fi
        dev_id=$(podman container inspect "$PREFIX" --format '{{.Id}}')
        cp "$STATE/maintenance-home-setup-complete" "$LOG/$CASE_KEY/maintenance-home-receipt"
        podman stop "$PREFIX" >/dev/null
        if lifecycle_capture cli connection-info; then matrix_die 'attachment accepted stopped maintenance container'; fi
        grep -Fq "run 'jailbox up-maintain' before attaching" "$LOG/$CASE_KEY/command" ||
            matrix_die 'stopped maintenance attachment did not recommend maintenance launch'
        expect_success up-maintain
        [[ $(podman container inspect "$PREFIX" --format '{{.Id}}') = "$dev_id" ]] ||
            matrix_die 'maintenance resume replaced development container'
        cmp -s "$LOG/$CASE_KEY/maintenance-home-receipt" "$STATE/maintenance-home-setup-complete" ||
            matrix_die 'maintenance resume changed setup receipt'
        assert_maintenance_ready present resumed
        JAILBOX_CONFIG_DEV_IMAGE='' expect_success stop
        assert_maintenance_removed
        expect_success up-maintain
        expect_success --clean
        require_absent volume "$HOME_VOLUME"
        require_absent volume "$PREFIX-maintenance-home"
        [[ ! -e "$STATE" ]] || matrix_die 'clean retained maintenance records'
        # Maintenance also works without ever initializing a normal home.
        expect_success up-maintain
        assert_maintenance_ready absent standalone
        expect_success stop
        assert_maintenance_removed absent
        [[ $(fault_inventory) = absent ]] || matrix_die 'maintenance-only cleanup left resources'
    fi
    if [[ "$policy" = host-forwarding ]]; then
        local log_before="$LOG/$CASE_KEY/policy-matches-before.csv"
        cp "$STATE/policy-matches.csv" "$log_before"
        expect_success stop
        cmp -s "$log_before" "$STATE/policy-matches.csv" || matrix_die 'stop changed retained match log'
        expect_success up
        assert_forwarding_ready
        expect_success --clean
        [[ ! -e "$STATE/policy-matches.csv" ]] || matrix_die 'clean retained policy match log'
    fi
    lifecycle_require_fault_coverage "$trace" "$command" "$policy" || matrix_die 'persistent mutation coverage regressed'
    cases=$(lifecycle_fault_cases "$trace" "$command" "$policy" "$piece" "$pieces") || matrix_die 'could not select interruption cases'
    if [[ -n "$cases" ]]; then printf '%s\n' "$cases" >> "$LOG/expected-faults"; fi
    matrix_case_pass
    # The loop body runs commands that may read stdin; keep the cases off it.
    mapfile -t interruptions <<< "$cases"
    for interruption in "${interruptions[@]}"; do
        [[ -n "$interruption" ]] || continue
        fault=${interruption##*.}
        point=${interruption%.*}
        point=${point##*.}
        matrix_case_begin "$interruption"
        fault_baseline "$command" "$policy"
        home_preexisting=false
        if exists volume "$HOME_VOLUME"; then home_preexisting=true; fi
        if [[ "$policy" = resume || "$policy" = git-relay-resume ]]; then
            dev_id=$(podman container inspect "$PREFIX" --format '{{.Id}}')
            proxy_id=$(podman container inspect "$PREFIX-proxy" --format '{{.Id}}')
            podman network inspect "$NETWORK-internal" "$NETWORK-external" --format '{{.ID}}' > "$LOG/$CASE_KEY/networks-before"
            filesystem_snapshot "$GENERATION" > "$LOG/$CASE_KEY/generation-before"
        fi
        export LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live" LIFECYCLE_FAULT_AT="$point" LIFECYCLE_FAULT_MODE="$fault"
        : > "$LIFECYCLE_EVENTS"
        result=0
        if [[ "$fault" = barrier ]]; then
            interrupt_at_barrier "$command"
            result=137
        else
            lifecycle_capture cli "$command" || result=$?
        fi
        cp "$LIFECYCLE_EVENTS" "$LOG/$CASE_KEY/events"
        [[ $(wc -l < "$LIFECYCLE_EVENTS") -ge "$point" ]] || matrix_die 'fault point not reached'
        lifecycle_same_fault_event "$trace" "$LIFECYCLE_EVENTS" "$point" || matrix_die 'fault point reached a different operation'
        unset LIFECYCLE_EVENTS LIFECYCLE_FAULT_AT LIFECYCLE_FAULT_MODE
        inventory=$(fault_inventory) || matrix_die "could not observe interrupted inventory"
        if [[ "$policy" = git-relay-resume ]]; then
            matrix_observe_fault interrupted readiness live-forwarding
        else
            matrix_observe_fault interrupted readiness
        fi
        if [[ "$contract" = launch && "$policy" = git-relay* ]]; then
            if [[ "$policy" = git-relay-new ]]; then
                if [[ "$result" != 0 && "$fault" != barrier ]]; then assert_relay_absent; fi
                if [[ "$fault" = barrier && $(sed -n "${point}p" "$trace") = git\ *\ clone\ * ]]; then
                    # Git completed the private clone, but the core was
                    # interrupted before publication. No partial clone or
                    # registration may be visible at the final locations.
                    assert_relay_absent
                fi
            else
                assert_relay_retained
                if [[ "$policy" = git-relay-resume ]]; then
                    assert_relay_resume_state
                elif [[ "$policy" = git-relay-existing ]]; then
                    assert_relay_registration
                elif [[ "$result" != 0 && "$fault" != barrier ]]; then
                    assert_relay_registration_absent
                fi
            fi
        fi
        if [[ "$contract" = launch ]]; then
            if [[ "$home_preexisting" = true ]]; then assert_marker keep; fi
            if [[ "$policy" = resume || "$policy" = git-relay-resume ]]; then
                [[ $(podman container inspect "$PREFIX" --format '{{.Id}}') = "$dev_id" ]] || matrix_die 'interrupted resume replaced development survivor'
                [[ $(podman container inspect "$PREFIX-proxy" --format '{{.Id}}') = "$proxy_id" ]] || matrix_die 'interrupted resume replaced proxy survivor'
                podman network inspect "$NETWORK-internal" "$NETWORK-external" --format '{{.ID}}' > "$LOG/$CASE_KEY/networks-after"
                cmp -s "$LOG/$CASE_KEY/networks-before" "$LOG/$CASE_KEY/networks-after" || matrix_die 'interrupted resume replaced networks'
                filesystem_snapshot "$GENERATION" > "$LOG/$CASE_KEY/generation-after"
                cmp -s "$LOG/$CASE_KEY/generation-before" "$LOG/$CASE_KEY/generation-after" || matrix_die 'interrupted resume changed credentials'
                if grep -Eq '^podman (stop|rm) ' "$LOG/$CASE_KEY/events"; then matrix_die 'interrupted resume removed or stopped survivors'; fi
                [[ "$result" != 0 ]] || assert_service
            elif [[ "$result" = 0 ]]; then
                # Some idempotent operations can confirm success even
                # after a tool reports failure. Success still owes all
                # readiness checks, not merely surviving resources.
                assert_service
            elif [[ "$fault" != barrier ]]; then
                require_absent container "$PREFIX"
                require_absent container "$PREFIX-proxy"
                require_absent network "$NETWORK-internal"
                require_absent network "$NETWORK-external"
                require_absent network "$NETWORK"
                [[ ! -e "$GENERATION" ]] || matrix_die 'handled failure left generation material'
                [[ ! -e "$STATE/forwarding" ]] || matrix_die 'handled failure left forwarding state'
                if compgen -G "$STATE/.ssh-generation.*" >/dev/null; then matrix_die 'handled failure left partial generation'; fi
                if [[ "$home_preexisting" = false ]]; then require_absent volume "$HOME_VOLUME"; fi
                if [[ "$policy" = maintenance ]]; then assert_maintenance_removed; fi
            fi
            recovery=stop
            retained=new
            if [[ "$home_preexisting" = true ]]; then retained=keep; fi
        else
            assert_partial_cleanup "$policy" "$command"
            recovery="$command"
            retained=delete
            if [[ "$contract:$policy" = stop:false ]]; then retained=keep; fi
        fi
        # A hard interruption immediately after native remote add leaves
        # the pre-published receipt. Verify that explicit clean can remove
        # the new registration without losing any ordinary remote.
        if [[ "$contract" = launch && "$policy" = git-relay-new && "$fault" = barrier &&
            $(sed -n "${point}p" "$trace") = git\ remote\ add\ jailbox\ jailbox::* ]]; then
            assert_relay_registration
            recovery=--clean
        fi
        # These cases have valid home metadata. Stop/clean is the
        # owning recovery for interrupted operations; execute it.
        if [[ "$policy" = git-relay-resume ]]; then
            if lifecycle_capture cli up; then
                [[ $(podman container inspect "$PREFIX" --format '{{.Id}}') = "$dev_id" ]] || matrix_die 'retry replaced development survivor'
                assert_resumed_relay
            else
                grep -Fq 'jailbox stop' "$LOG/$CASE_KEY/command" || matrix_die 'retry did not provide recovery guidance'
            fi
            assert_relay_resume_state
        fi
        expect_success "$recovery"
        if [[ "$policy" = maintenance ]]; then assert_maintenance_removed; fi
        if [[ "$policy" = git-relay-resume ]]; then
            assert_relay_resume_state
        fi
        if [[ "$contract" = launch && "$policy" = git-relay-new && "$recovery" = --clean ]]; then
            assert_relay_absent
        fi
        [[ ! -e "$STATE/forwarding" ]] || matrix_die 'recovery left forwarding state'
        if [[ "$policy" = host-forwarding ]]; then
            grep -Fxq '2026-01-01T00:00:00Z,,hostname,matched' "$STATE/policy-matches.csv" || matrix_die 'launch rollback lost retained match records'
        fi
        if [[ "$policy" != git-relay-resume && ( "$contract:$policy" = launch:new-ephemeral || "$contract:$policy" = launch:home-setup ||
            "$contract:$policy" = launch:host-forwarding || "$contract:$policy" = launch:git-relay-* ) ]]; then
            require_absent volume "$HOME_VOLUME"
        fi
        if [[ "$contract" != launch ]]; then
            assert_cleanup "$command" "$policy"
            if [[ "$policy" = git-relay ]]; then assert_relay_absent; fi
        fi
        export MATRIX_EXPECT_MODE=normal
        expect_success up
        assert_service
        if [[ "$policy" = home-setup ]]; then assert_setup_marker; fi
        if [[ "$policy" = host-forwarding ]]; then assert_forwarding_ready; fi
        if [[ "$policy" = git-relay* ]]; then
            assert_relay_ready
            if [[ "$contract" = launch && "$policy" != git-relay-new ]]; then assert_relay_retained; fi
        fi
        if [[ "$contract:$policy" = launch:none ]]; then
            # Forced termination may leave a newly created persistent
            # home, but it had no pre-existing user marker to retain.
            assert_marker new
        else
            assert_marker "$retained"
        fi
        matrix_observe recovered running allow readiness
        matrix_case_pass
    done
}

# The worker starts with an empty repository for ordinary lifecycle cases.
# Commit one stable fixture and give the relay a real, local bare destination.
prepare_relay_fault_fixture() {
    export LIFECYCLE_RELAY_FIXTURE=true
    export JAILBOX_CONFIG_GIT_RELAY=hold
    if [[ ! -d "$FIXTURE/relay-upstream.git" ]]; then
        printf 'relay baseline\n' > "$PROJECT/relay-baseline"
        git -C "$PROJECT" add relay-baseline
        git -C "$PROJECT" commit -qm 'relay lifecycle fixture'
        git init -q --bare -b main "$FIXTURE/relay-upstream.git"
        git -C "$PROJECT" remote add origin "$FIXTURE/relay-upstream.git"
        git -C "$PROJECT" push -q origin HEAD:refs/heads/main
    fi
}

run_reconnection() {
    local mode=$1
    matrix_case_begin "reconnect.$mode"
    reset_fixture
    if [[ "$mode" != forwarding ]]; then
        prepare_relay_fault_fixture
        if [[ "$mode" = direct ]]; then export JAILBOX_CONFIG_GIT_RELAY=direct; fi
    fi
    lifecycle_capture python3 -B "$ROOT/tests/lib/lifecycle_reconnection.py" \
        "$mode" "$LOG/$CASE_KEY" "$LIFECYCLE_CLI" "$PROJECT" "$PREFIX" "$STATE" || {
        cat "$LOG/$CASE_KEY/command" >&2
        matrix_die 'reconnection scenario failed'
    }
    reset_fixture
    matrix_case_pass
}

assert_relay_registration() {
    [[ $(git -C "$PROJECT" config --get remote.jailbox.url) = "jailbox::$HASH" &&
        -f "$STATE/git-relay/review-registration" ]] || matrix_die 'review registration was lost'
    [[ $(git -C "$PROJECT" config --get remote.origin.url) = "$FIXTURE/relay-upstream.git" ]] ||
        matrix_die 'ordinary host remote was changed'
}

assert_relay_registration_absent() {
    if git -C "$PROJECT" remote | grep -Fxq jailbox; then matrix_die 'new review remote survived rollback or clean'; fi
    [[ ! -e "$STATE/git-relay/review-registration" ]] || matrix_die 'review registration survived rollback or clean'
    [[ $(git -C "$PROJECT" config --get remote.origin.url) = "$FIXTURE/relay-upstream.git" ]] ||
        matrix_die 'ordinary host remote was removed'
}

assert_relay_ready() {
    [[ $(cat "$STATE/git-relay/clone/relay-baseline") = 'relay baseline' &&
        -d "$STATE/git-relay/clone/.git" && -d "$STATE/git-relay/incoming" &&
        -d "$STATE/git-relay/served" && -f "$STATE/git-relay/manifest.json" ]] ||
        matrix_die 'launch did not publish a complete Git relay'
    compgen -G "$STATE/git-relay/mirror-*" >/dev/null || matrix_die 'relay mirror missing'
    assert_relay_registration
    local remote
    remote=$(ssh -F "$GENERATION/ssh_config" "$PREFIX" '/usr/bin/git -C /home/jailbox/project config --local --get remote.origin.url') ||
        matrix_die 'clone has no local relay remote configuration'
    [[ "$remote" = 'ext::/usr/local/lib/jailbox/jailbox-container dev git origin %S' ]] ||
        matrix_die 'clone local remote does not select its relay'
}

assert_relay_retained() {
    [[ $(cat "$STATE/git-relay/clone/unpublished-marker") = retained ]] ||
        matrix_die 'launch rollback lost existing clone work'
}

assert_relay_resume_state() {
    assert_relay_retained
    assert_relay_registration
    [[ -d "$STATE/git-relay/incoming" && -d "$STATE/git-relay/served" ]] ||
        matrix_die 'resume lost relay repositories'
    compgen -G "$STATE/git-relay/mirror-*" >/dev/null || matrix_die 'resume lost relay mirror'
}

assert_resumed_relay() {
    assert_relay_ready
    assert_relay_retained
    assert_marker keep
    ssh -F "$GENERATION/ssh_config" "$PREFIX" '/usr/bin/git -C /home/jailbox/project fetch -q origin' ||
        matrix_die 'resumed Git relay cannot fetch'
}

assert_relay_absent() {
    [[ ! -e "$STATE/git-relay/clone" && ! -L "$STATE/git-relay/clone" ]] ||
        matrix_die 'new or cleaned clone survived'
    assert_relay_registration_absent
}

assert_forwarding_ready() {
    local result
    result=$(cd "$PROJECT" && "$ROOT/src/jailbox" exec hostname) || matrix_die 'forwarding did not accept the host command'
    [[ "$result" = "$(hostname)" ]] || matrix_die 'forwarded hostname did not run on the host'
    [[ -f "$STATE/policy-matches.csv" ]] || matrix_die 'policy match log is absent'
    grep -Fq ',"""hostname""",matched' "$STATE/policy-matches.csv" || matrix_die 'forwarding did not log a match'
}

assert_maintenance_ready() {
    require_present volume "$PREFIX-maintenance-home"
    [[ -f "$STATE/maintenance-home-setup-complete" ]] || matrix_die 'maintenance setup record missing'
    [[ $(podman exec "$PREFIX" cat /home/jailbox/setup-marker) = maintenance ]] || matrix_die 'maintenance setup mode missing'
    podman exec -w /home/jailbox/project "$PREFIX" sh -c 'test ! -e maintenance-hidden && mkdir maintenance-hidden && rmdir maintenance-hidden && touch maintenance-probe && rm maintenance-probe' ||
        matrix_die 'maintenance did not preserve clone separation and lift ordinary project mounts'
    assert_maintenance_normal_home "${1:-present}"
    observe_connection allow "$LOG/$CASE_KEY/maintenance-connection-${2:-launch}" maintenance
}

assert_maintenance_removed() {
    require_absent volume "$PREFIX-maintenance-home"
    [[ ! -e "$STATE/maintenance-home-setup-complete" ]] || matrix_die 'maintenance receipt survived stop'
    assert_maintenance_normal_home "${1:-present}"
}

assert_maintenance_normal_home() {
    if [[ "$1" = absent ]]; then
        require_absent volume "$HOME_VOLUME"
        [[ ! -e "$STATE/home-setup-complete" ]] || matrix_die 'maintenance created a normal home receipt'
    else
        cmp -s "$LOG/$CASE_KEY/normal-home-receipt" "$STATE/home-setup-complete" || matrix_die 'persistent receipt changed'
        assert_marker keep
    fi
}

assert_setup_marker() {
    local path
    path=$(volume_path) || matrix_die 'could not find setup home'
    [[ $(podman unshare cat "$path/setup-marker") = initialized && -f "$STATE/home-setup-complete" ]] ||
        matrix_die 'home setup or completion record is missing'
}

run_failed_resume() {
    local policy missing before_id before_proxy observed
    for policy in false true; do
        for missing in false true; do
            matrix_case_begin "failed-resume.$policy.missing-proxy-$missing"
            construct stopped-ephemeral egress "$policy" "$policy"
            if [[ "$missing" = true ]]; then podman rm -f "$PREFIX-proxy" >/dev/null; fi
            before_id=$(podman container inspect "$PREFIX" --format '{{.Id}}')
            before_proxy=""
            if [[ "$missing" = false ]]; then before_proxy=$(podman container inspect "$PREFIX-proxy" --format '{{.Id}}'); fi
            filesystem_snapshot "$GENERATION" > "$LOG/$CASE_KEY/generation-before"
            export LIFECYCLE_FAIL_SSH=true LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live"
            : > "$LIFECYCLE_EVENTS"
            if lifecycle_capture cli up; then matrix_die 'injected readiness failure succeeded'; fi
            cp "$LIFECYCLE_EVENTS" "$LOG/$CASE_KEY/events"
            unset LIFECYCLE_FAIL_SSH LIFECYCLE_EVENTS
            grep -Fxq "podman start $PREFIX" "$LOG/$CASE_KEY/events" || matrix_die 'readiness failure did not follow survivor start'
            if grep -Eq '^podman (stop|rm) ' "$LOG/$CASE_KEY/events"; then matrix_die 'failed resume attempted to stop or remove a survivor/dependency'; fi
            [[ $(podman container inspect "$PREFIX" --format '{{.Id}}') = "$before_id" ]] || matrix_die 'failed resume replaced survivor'
            filesystem_snapshot "$GENERATION" > "$LOG/$CASE_KEY/generation-after"
            cmp -s "$LOG/$CASE_KEY/generation-before" "$LOG/$CASE_KEY/generation-after" || matrix_die 'failed resume changed SSH generation'
            require_present container "$PREFIX-proxy"
            if [[ "$missing" = false ]]; then
                [[ $(podman container inspect "$PREFIX-proxy" --format '{{.Id}}') = "$before_proxy" ]] || matrix_die 'failed resume replaced proxy survivor'
            else
                grep -q 'Retained dependency' "$LOG/$CASE_KEY/command" || matrix_die 'missing retained dependency diagnosis'
            fi
            observed=$(podman container inspect "$PREFIX" --format '{{.State.Status}}')
            lifecycle_reports_state "$LOG/$CASE_KEY/command" "$PREFIX" "$observed" || matrix_die 'diagnosis differs from final observed state'
            assert_marker keep
            matrix_observe_fault failed-resume
            grep -q 'jailbox stop' "$LOG/$CASE_KEY/command" || matrix_die 'missing explicit recovery'
            expect_success stop
            assert_cleanup stop "$policy"
            expect_success up
            assert_service
            if [[ "$policy" = false ]]; then assert_marker keep; else assert_marker delete; fi
            matrix_observe recovered running allow
            matrix_case_pass
        done
    done
}

run_removal_failure() {
    local point
    matrix_case_begin failed-new-container-cleanup
    fault_baseline up false
    export LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live"
    : > "$LIFECYCLE_EVENTS"
    expect_success up
    # Locate the development creation operation by its exact --name argument,
    # independently of helper launches and proxy creation.
    point=$(awk -v name="$PREFIX" '$1 == "podman" && $2 == "run" { for (i=3;i<NF;i++) if ($i == "--name" && $(i+1) == name) print NR }' "$LIFECYCLE_EVENTS")
    cp "$LIFECYCLE_EVENTS" "$LOG/$CASE_KEY/reference"
    unset LIFECYCLE_EVENTS
    [[ "$point" =~ ^[0-9]+$ ]] || matrix_die 'development creation event missing'
    fault_baseline up false
    export LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live" LIFECYCLE_FAULT_AT="$point" LIFECYCLE_FAULT_MODE=after LIFECYCLE_FAIL_REMOVE=true
    : > "$LIFECYCLE_EVENTS"
    if lifecycle_capture cli up; then matrix_die 'creation failure succeeded'; fi
    lifecycle_same_fault_event "$LOG/$CASE_KEY/reference" "$LIFECYCLE_EVENTS" "$point" || matrix_die 'creation fault reached a different operation'
    unset LIFECYCLE_EVENTS LIFECYCLE_FAULT_AT LIFECYCLE_FAULT_MODE LIFECYCLE_FAIL_REMOVE
    require_present container "$PREFIX"
    require_present container "$PREFIX-proxy"
    require_present network "$NETWORK-internal"
    require_present network "$NETWORK-external"
    [[ -f "$GENERATION/key" && -f "$GENERATION/container-id" ]] || matrix_die 'failed container removal lost credentials'
    grep -q 'cleanup could not remove' "$LOG/$CASE_KEY/command" || matrix_die 'missing incomplete-cleanup diagnosis'
    assert_marker keep
    matrix_observe_fault failed-cleanup
    expect_success stop
    expect_success up
    assert_service
    assert_marker keep
    matrix_observe recovered running allow
    matrix_case_pass
}

run_existing_dependency_failure() {
    local baseline proxy_id name
    for baseline in networks-only missing-dev; do
        matrix_case_begin "failed-create.$baseline"
        construct "$baseline" egress false false
        proxy_id=""
        if exists container "$PREFIX-proxy"; then proxy_id=$(podman container inspect "$PREFIX-proxy" --format '{{.Id}}'); fi
        for name in "$NETWORK-internal" "$NETWORK-external"; do
            podman network inspect "$name"
        done > "$LOG/$CASE_KEY/networks-before"
        find "$STATE" -type f -exec sha256sum {} + | LC_ALL=C sort > "$LOG/$CASE_KEY/material-before"
        export LIFECYCLE_FAIL_SSH=true
        if lifecycle_capture cli up; then matrix_die 'new-generation readiness failure succeeded'; fi
        unset LIFECYCLE_FAIL_SSH
        require_absent container "$PREFIX"
        [[ ! -e "$GENERATION" ]] || matrix_die 'failed new generation retained credentials'
        if [[ -n "$proxy_id" ]]; then
            [[ $(podman container inspect "$PREFIX-proxy" --format '{{.Id}}') = "$proxy_id" ]] || matrix_die 'rollback replaced proxy survivor'
        else
            require_absent container "$PREFIX-proxy"
        fi
        for name in "$NETWORK-internal" "$NETWORK-external"; do
            podman network inspect "$name"
        done > "$LOG/$CASE_KEY/networks-after"
        cmp -s "$LOG/$CASE_KEY/networks-before" "$LOG/$CASE_KEY/networks-after" || matrix_die 'rollback changed pre-existing networks'
        find "$STATE" -type f -exec sha256sum {} + | LC_ALL=C sort > "$LOG/$CASE_KEY/material-after"
        cmp -s "$LOG/$CASE_KEY/material-before" "$LOG/$CASE_KEY/material-after" || matrix_die 'rollback changed pre-existing runtime content'
        assert_marker keep
        matrix_observe failed-create stopped refuse
        grep -q 'jailbox stop' "$LOG/$CASE_KEY/command" || matrix_die 'missing explicit recovery'
        expect_success stop
        expect_success up
        assert_service
        assert_marker keep
        matrix_observe recovered running allow
        matrix_case_pass
    done
}

run_home_inspection_failure() {
    local policy command retained contract
    validate_lifecycle_contracts
    for policy in false true; do
        for command in "${CLI_LIFECYCLE_COMMANDS[@]}"; do
            [[ "$command" != up-maintain ]] || continue # Normal-mode fixture.
            contract=${LIFECYCLE_COMMAND_CONTRACTS[$command]}
            matrix_case_begin "home-inspection.$policy.$command"
            construct running egress "$policy" "$policy"
            snapshot > "$LOG/$CASE_KEY/inspection-before"
            export LIFECYCLE_FAIL_HOME_INSPECT="$HOME_VOLUME" LIFECYCLE_EVENTS="$LOG/$CASE_KEY/events.live"
            : > "$LIFECYCLE_EVENTS"
            matrix_observe inspection-error running refuse
            if [[ "$contract" = clean ]]; then
                # Explicit clean does not depend on reading retention metadata.
                expect_success "$command"
            else
                if lifecycle_capture cli "$command"; then matrix_die 'home inspection failure was ignored'; fi
                [[ ! -s "$LIFECYCLE_EVENTS" ]] || matrix_die 'inspection failure attempted lifecycle mutation'
                snapshot > "$LOG/$CASE_KEY/inspection-after"
                cmp -s "$LOG/$CASE_KEY/inspection-before" "$LOG/$CASE_KEY/inspection-after" || matrix_die 'inspection failure changed existing state'
                grep -Eiq 'inspect.*retention|retention.*inspect' "$LOG/$CASE_KEY/command" || matrix_die 'missing operational inspection diagnosis'
                if grep -Eq 'jailbox (stop|--clean)' "$LOG/$CASE_KEY/command"; then matrix_die 'inspection error recommended destructive recovery'; fi
            fi
            unset LIFECYCLE_FAIL_HOME_INSPECT LIFECYCLE_EVENTS
            # Resolve the engine error and retry the requested command; do not
            # substitute corrupt-label cleanup for an operational failure.
            if [[ "$contract" != clean ]]; then expect_success "$command"; fi
            if [[ "$contract" != launch ]]; then assert_cleanup "$command" "$policy"; fi
            retained=delete
            if [[ "$contract" = launch || "$contract:$policy" = stop:false ]]; then retained=keep; fi
            expect_success up
            assert_service
            assert_marker "$retained"
            matrix_observe recovered running allow
            matrix_case_pass
        done
    done
}

# Faults interrupt known-good creation/resume/cleanup, not arbitrary policy
# edits. Independently inspect the remaining completeness and live services;
# never infer health from status or the failed launch's return code.
fault_attachment() {
    local forwarding_check=${1:-files}
    local name subnet url="" attempt running recorded actual
    [[ "$forwarding_check" = files || "$forwarding_check" = live-forwarding ]] ||
        matrix_die 'unknown fault attachment forwarding check'
    for name in "$PREFIX" "$PREFIX-proxy"; do
        if [[ "$name" = "$PREFIX-proxy" && -z ${JAILBOX_CONFIG_EGRESS_ALLOW_0:-} ]]; then continue; fi
        if ! exists container "$name"; then
            printf 'refuse\n'; return
        fi
        running=$(podman container inspect "$name" --format '{{.State.Running}}') || matrix_die "cannot inspect fault running state"
        if [[ "$running" != true ]]; then
            printf 'refuse\n'; return
        fi
    done
    if [[ ! -f "$GENERATION/container-id" || ! -f "$GENERATION/ssh_config" ]]; then
        printf 'refuse\n'; return
    fi
    # A running container and working SSH are not sufficient when the
    # fixture requires forwarding. Cleanup retires it before removing the
    # container; an interrupted cleanup must refuse subsequent attachment.
    # Resume can be interrupted just after starting the asynchronous
    # service. Its live-probe check below waits for that startup to settle.
    if [[ "$forwarding_check" != live-forwarding &&
        ( -n ${JAILBOX_CONFIG_HOST_COMMAND_POLICY:-} || ${JAILBOX_CONFIG_GIT_RELAY:-off} != off ) ]]; then
        if [[ ! -f "$STATE/forwarding/manifest" || ! -S "$STATE/forwarding/control.sock" ||
            ! -S "$STATE/forwarding/requests.sock" ]]; then
            printf 'refuse\n'; return
        fi
    fi
    local setup_record="$STATE/home-setup-complete"
    if [[ $(podman container inspect "$PREFIX" --format '{{index .Config.Labels "jailbox.launch-mode"}}') = maintenance ]]; then
        setup_record="$STATE/maintenance-home-setup-complete"
    fi
    if [[ -n ${JAILBOX_CONFIG_HOME_SETUP_SCRIPT:-} && ! -f "$setup_record" ]]; then
        printf 'refuse\n'; return
    fi
    recorded=$(cat "$GENERATION/container-id") || matrix_die 'cannot read fault receipt'
    actual=$(podman container inspect "$PREFIX" --format '{{.Id}}') || matrix_die 'cannot inspect fault identity'
    if [[ "$recorded" != "$actual" ]]; then printf 'refuse\n'; return; fi
    if [[ -n ${JAILBOX_CONFIG_EGRESS_ALLOW_0:-} ]]; then
        subnet=$(podman network inspect "$NETWORK-internal" --format '{{(index .Subnets 0).Subnet}}') || matrix_die 'cannot inspect fault subnet'
        url="http://${subnet%.0/24}.2:8888"
    fi
    for attempt in 1 2 3; do
        if ssh -F "$GENERATION/ssh_config" -o ConnectTimeout=3 "$PREFIX" true >/dev/null 2>&1; then break; fi
        if [[ "$attempt" = 3 ]]; then printf 'refuse\n'; return; fi
        sleep 1
    done
    if [[ "$forwarding_check" = live-forwarding ]]; then
        local response challenge expected result
        for attempt in 1 2 3; do
            if response=$("$ROOT/src/libexec/jailbox-core" dev check "$STATE/forwarding" "$actual" 2>/dev/null); then
                read -r challenge expected <<< "$response"
                if result=$(ssh -F "$GENERATION/ssh_config" -o ConnectTimeout=3 "$PREFIX" "/usr/local/lib/jailbox/jailbox-container dev probe $challenge" 2>/dev/null) &&
                    [[ "$result" = "$expected" ]]; then break; fi
            fi
            if [[ "$attempt" = 3 ]]; then printf 'refuse\n'; return; fi
            sleep 1
        done
    fi
    if [[ -n "$url" ]]; then
        if ! podman exec -i "$PREFIX" bash -s -- "$url" < "$ROOT/tests/lib/sandbox/check-fault-proxy.sh"; then printf 'refuse\n'; return; fi
    fi
    printf 'allow\n'
}

matrix_observe_fault() {
    local inventory attachment
    inventory=$(fault_inventory) || matrix_die 'could not observe fault inventory'
    attachment=$(fault_attachment "${3:-files}") || matrix_die 'could not establish fault attachment expectation'
    matrix_observe "$1" "$inventory" "$attachment" "${2:-full}"
}
