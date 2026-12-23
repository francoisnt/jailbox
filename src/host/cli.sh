# Machine CLI syntax, help rendering, and dispatch mappings.


# Each handler owns its setup and behavior. Membership comes from public-api.sh;
# validate_cli_implementation rejects missing or undeclared handlers.
declare -A CLI_COMMAND_HANDLERS=(
    [exec]=run_exec [shell]=run_shell [up]=run_up [stop]=run_stop [reset]=run_reset
    [review-prepare]=run_review_prepare [review-apply]=run_review_apply
    [config-schema]=run_config_schema [status]=run_status
    [connection-info]=run_connection_info [validate]=run_validate [ssh-config]=run_ssh_config [--clean]=run_clean
    [--version]=run_version [--help]=usage
)


usage() {
    local flag synopsis="" separator=""

    synopsis+='['
    for flag in "${CLI_FLAGS_WITHOUT_VALUES[@]}"; do
        synopsis+="$separator$flag"
        separator='|'
    done
    synopsis+=']'

    cat <<EOF_USAGE
Usage: $(basename "$0") $synopsis

Launch this project inside a hardened jailbox container.

Options:
EOF_USAGE

    for flag in "${CLI_FLAGS_WITHOUT_VALUES[@]}"; do
        printf '  %-14s %s\n' "$flag" "$(cli_flag_help "$flag")"
    done
}

validate_cli_implementation() {
    local command handler
    public_api_validate_mapping 'command handlers' CLI_FLAGS_WITHOUT_VALUES CLI_COMMAND_HANDLERS
    for command in "${CLI_FLAGS_WITHOUT_VALUES[@]}"; do
        handler=${CLI_COMMAND_HANDLERS[$command]}
        [[ "$handler" =~ ^[a-z_][a-z0-9_]*$ ]] || public_api_error "invalid handler for '$command'"
    done
}

parse_args() {
    if cli_command_accepts_arguments "${1:-}"; then
        return 0
    fi
    if [ "$#" -gt 1 ]; then
        echo "Error: unexpected argument: $2" >&2
        usage >&2
        exit 2
    fi
    if ! is_cli_flag_allowed "${1:-}"; then
        usage >&2
        exit 2
    fi
}
