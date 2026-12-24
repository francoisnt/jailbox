#!/bin/bash
# Human-readable test output. Keep snapshots, protocol records and assertion
# inputs in their original byte format; timestamp their diagnostic captures.
# One checkout identity follows nested test tools; copied fixtures must not
# silently switch the meaning of relative paths in an enclosing run's logs.
TEST_LOG_REPOSITORY_ROOT=${JAILBOX_TEST_LOG_ROOT:-$(cd "${BASH_SOURCE[0]%/*}/../.." && pwd -P)} || return 1
# One UTC directory belongs to a test invocation and follows its child suites.
# Copied test repositories must create their own run instead of writing into
# the enclosing gate's logs. Names use UTC with millisecond precision.
test_run_directory() {
    local repository=$1 stamp
    if [[ ${JAILBOX_TEST_RUN_REPOSITORY:-} != "$repository" || -z ${JAILBOX_TEST_RUN_DIR:-} ]]; then
        stamp=$(python3 -c 'from datetime import datetime, timezone; print(datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z").replace("T", "_").replace(":", "-"))') || return 1
        mkdir -p "$repository/testlog" || return 1
        # Refuse a collision rather than mixing two runs' output.
        mkdir "$repository/testlog/$stamp" || return 1
        JAILBOX_TEST_RUN_DIR="$repository/testlog/$stamp"
        export JAILBOX_TEST_RUN_DIR JAILBOX_TEST_RUN_REPOSITORY="$repository"
    fi
}

test_suite_directory() {
    local repository=$1 gate=$2 suite=$3
    if [[ ${JAILBOX_TEST_RUN_REPOSITORY:-} = "$repository" ]]; then
        gate=${JAILBOX_TEST_GATE:-$gate}
    fi
    test_run_directory "$repository" || return 1
    TEST_SUITE_LOG_DIR="$JAILBOX_TEST_RUN_DIR/$gate/$suite"
    mkdir -p "$TEST_SUITE_LOG_DIR" || return 1
}

test_timestamp_stream() {
    local line delimiter
    local root=$TEST_LOG_REPOSITORY_ROOT
    local TZ=UTC
    while IFS= read -r line || [[ -n "$line" ]]; do
        if [[ ${JAILBOX_TEST_FORMAT_COMMANDS:-false} = true &&
              ( "$line" = ::group::* || "$line" = ::endgroup:: ) ]]; then
            printf '%s\n' "$line"
            continue
        fi
        # Only diagnostic text is rewritten, never paths passed to commands or
        # protocol/snapshot files. Quote the pattern to treat root literally.
        line=${line//"$root/"/}
        [[ "$line" != *"$root" ]] || line=${line%"$root"}.
        for delimiter in ' ' '"' "'" ':' ')' $'\t'; do
            line=${line//"$root$delimiter"/".$delimiter"}
        done
        # Buffered stage logs already carry their capture time when replayed.
        if [[ "$line" =~ ^[[:space:]]*\[[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z\] ]]; then
            printf '%s\n' "$line"
        else
            printf '[%(%Y-%m-%dT%H:%M:%SZ)T] %s\n' -1 "$line"
        fi
    done
}

# Re-enter the script with its normal shell options and traps. The pipeline
# joins the formatter before returning and preserves failures with pipefail.
test_log_entrypoint() {
    local script="$1"
    shift
    [[ ${JAILBOX_TEST_LOG_ACTIVE:-false} != true && ${JAILBOX_TEST_LOG_SCRIPT:-} != "$script" ]] || return 0
    local result=0
    export JAILBOX_TEST_LOG_ROOT="$TEST_LOG_REPOSITORY_ROOT"
    local terminal=false
    [[ ! -t 1 || ${TERM:-dumb} = dumb ]] || terminal=true
    JAILBOX_TEST_LOG_ACTIVE=true JAILBOX_TEST_PROGRESS_TERMINAL=$terminal JAILBOX_TEST_LOG_SCRIPT="$script" bash "$script" "$@" 2>&1 |
        JAILBOX_TEST_FORMAT_COMMANDS=true test_timestamp_stream |
        test_display_stream || result=$?
    exit "$result"
}


# Coordinators retain their own clock; only the cadence policy is shared.
test_progress_due() {
    local interval=15
    [[ ${JAILBOX_TEST_PROGRESS_TERMINAL:-false} != true ]] || interval=1
    (($2 - $1 >= interval))
}

# An explicit record, consumed by the display layer before printing the summary.
# An empty completion clears interrupted progress without adding a visible line.
test_progress_complete() {
    printf 'Progress complete: '
    # shellcheck disable=SC2059 # Callers supply a literal printf format and arguments.
    if (($#)); then printf "$@"; else printf '\n'; fi
}

# Only the outermost terminal consumer draws progress. Nested formatters and
# saved logs retain plain timestamped records; workers never move the cursor.
# The optional width exercises terminal rendering without a PTY in unit tests.
test_display_stream() {
    local fixed_width=${1:-} width line message status="" interactive=false
    if [[ -n "$fixed_width" || ( -t 1 && ${TERM:-dumb} != dumb ) ]]; then interactive=true; fi
    while IFS= read -r line || [[ -n "$line" ]]; do
        message=${line#\[*\] }
        if [[ "$message" = 'Progress complete: '* ]]; then
            [[ -z "$status" ]] || printf '\r\033[2K'
            status=""
            [[ "$message" != 'Progress complete: ' ]] || continue
            line=${line/Progress complete: /}
            printf '%s\n' "$line"
            continue
        fi
        if [[ "$interactive" = false ]]; then printf '%s\n' "$line"; continue; fi
        if [[ "$message" = 'Progress: '* ]]; then
            status=${line/Progress: /}
        else
            [[ -z "$status" ]] || printf '\r\033[2K'
            printf '%s\n' "$line"
        fi
        if [[ -n "$status" ]]; then
            width=$fixed_width
            if [[ -z "$width" ]]; then width=$(tput cols 2>/dev/null </dev/tty) || width=80; fi
            [[ "$width" =~ ^[0-9]+$ && "$width" -gt 1 ]] || width=80
            printf '\r\033[2K%s' "$status"
            if (( ${#status} >= width )); then printf '\n'; status=""; fi
        fi
    done
    [[ -z "$status" ]] || printf '\r\033[2K%s\n' "$status"
    return 0
}

# Only coordinators emit results or CI control records. Worker logs are already
# timestamped, so command-like diagnostic text is never interpreted by Actions.
test_log_group() {
    local title=$1 file=$2
    if [[ ${GITHUB_ACTIONS:-false} = true ]]; then
        title=${title//'%'/'%25'}
        title=${title//$'\r'/'%0D'}
        title=${title//$'\n'/'%0A'}
        printf '::group::%s\n' "$title"
    else
        printf 'Details: %s\n' "$title"
    fi
    local result=0
    cat "$file" || result=$?
    [[ ${GITHUB_ACTIONS:-false} != true ]] || printf '::endgroup::\n'
    return "$result"
}
