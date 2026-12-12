#!/bin/bash
set -euo pipefail
command=${!#}
if [[ -n ${CONVERGENCE_SSH_CALLS:-} ]]; then printf '%s\n' "$command" >> "$CONVERGENCE_SSH_CALLS"; fi
if [[ "$command" = '/usr/local/lib/jailbox/jailbox-container dev readiness '* ]]; then
    exec "$CONVERGENCE_PYTHON" -I -B "$CONVERGENCE_TOOLS/ssh-readiness.py" "$2"
fi
if [[ -n ${CONVERGENCE_FORWARD_ROOT:-} ]]; then
    case "$command" in
        '/usr/local/lib/jailbox/jailbox-container dev hold') printf 'ready\n'; exec /bin/cat >/dev/null ;;
        '/usr/local/lib/jailbox/jailbox-container dev probe '*)
            exec python3 -I -B "$CONVERGENCE_FORWARD_ROOT/tests/fixtures/forwarding/probe.py" \
                "${2%/ssh-generation/ssh_config}/forwarding" "${command##* }"
            ;;
        '/bin/bash -c '*|'/bin/bash -lc '*) exit 0 ;;
    esac
fi
if [[ "$command" = 'cd /home/jailbox/project && exec bash -il' ]]; then
    [[ " $* " = *' -tt -- '* && -t 0 && -t 1 ]] || exit 99
    # Model the fixed transport without loading the test host's login files.
    cd "${CONVERGENCE_SHELL_DIRECTORY:-$CONVERGENCE_ENGINE}" || exit 1
    exec bash --noprofile --norc -il
fi
if [[ "$command" = '/usr/local/lib/jailbox/jailbox-container dev exec /home/jailbox/project '* ]]; then
    [[ " $* " = *' -T '* ]] || exit 99
    if [[ -n ${CONVERGENCE_EXEC_WAIT:-} ]]; then
        printf '%s\n' "$$" > "$CONVERGENCE_EXEC_WAIT"
        exec "$CONVERGENCE_REAL_SLEEP" 30
    fi
    exec bash "$CONVERGENCE_EXEC_HELPER" "${command##* }"
fi
# Model SSH eagerly reading input even for commands that do not need it.
if [[ ${CONVERGENCE_DRAIN_STDIN:-false} = true ]]; then cat >/dev/null; fi
if [[ -n ${CONVERGENCE_SSH_LOG:-} ]]; then printf '%s\n' "$command" >> "$CONVERGENCE_SSH_LOG"; fi
if [[ ${CONVERGENCE_SSH_FAILURE:-} == true ]]; then exit 255; fi
case "$command" in
    '/usr/local/lib/jailbox/jailbox-container dev git-config')
        if [[ -n ${CONVERGENCE_GIT_CONFIG_STATUS:-} ]]; then
            printf 'git-config\n' >> "$CONVERGENCE_LOG"
            if [[ "$CONVERGENCE_GIT_CONFIG_STATUS" = 3 ]]; then
                printf 'Error: a sandbox Git remote already uses jailbox-check\n' >&2
            fi
            exit "$CONVERGENCE_GIT_CONFIG_STATUS"
        fi
        ;;
    *'jailbox-manage-proxy enable'*|*'jailbox-manage-proxy disable'*) echo sync >> "$CONVERGENCE_LOG" ;;
    *'sh -s'*) cat >/dev/null ;;
esac
