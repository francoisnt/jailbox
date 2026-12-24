#!/bin/bash
# shellcheck source=tests/lib/lifecycle-contracts.sh
source "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lifecycle-contracts.sh"

lifecycle_require_fault_coverage() {
    local trace="$1" command="$2" policy="$3" requirements requirement minimum pattern count
    requirements=$(lifecycle_fault_requirements "$command" "$policy") || return 1
    while IFS='|' read -r requirement minimum pattern; do
        count=$(LC_ALL=C grep -Ec -- "$pattern" "$trace") || {
            [[ "$count" = 0 ]] || return 1
        }
        if ((count < minimum)); then
            printf 'Missing fault coverage [%s:%s]: %s (need %s, recorded %s)\n' \
                "$command" "$policy" "$requirement" "$minimum" "$count" >&2
            return 1
        fi
    done <<< "$requirements"
}

# Only the project ID in resource names differs between workers.
lifecycle_worker_neutral_event() {
    sed -E 's/jailbox-project-[0-9a-f]{12}(-|$)/jailbox-project-HASH\1/g'
}

lifecycle_same_fault_event() {
    local expected actual point="$3"
    [[ "$point" =~ ^[1-9][0-9]*$ ]] || return 1
    expected=$(sed -n "${point}p" "$1") || return 1
    actual=$(sed -n "${point}p" "$2") || return 1
    [[ -n "$expected" && "$expected" = "$actual" ]]
}

# Identity and state must occur in the same diagnostic record. Token boundaries
# prevent a proxy name or 'not-running' from satisfying the development record.
lifecycle_reports_state() {
    LC_ALL=C awk -v name="$2" -v state="$3" -f "${BASH_SOURCE[0]%/*}/lifecycle/reports-state.awk" "$1"
}
