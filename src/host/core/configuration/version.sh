# configuration — version

# The release stamp is data, never shell code. Keep this accessor shared with
# compatibility consumers so they use exactly the token printed by --version.
read_jailbox_version() {
    local -n result=$1
    local stamp="$SCRIPT_DIR/VERSION" value='' token

    if [[ ! -e "$stamp" && ! -L "$stamp" ]]; then
        result=dev
        return 0
    fi
    # Read through EOF to retain the newline. An early successful read found
    # a NUL delimiter and invalidates the stamp.
    if [[ ! -f "$stamp" || -L "$stamp" || ! -r "$stamp" ]] ||
        IFS= read -r -d '' value < "$stamp"; then
        printf 'Error: invalid jailbox version stamp.\n' >&2
        return 1
    fi
    token=${value%$'\n'}
    if [[ "$value" != "$token"$'\n' || ! "$token" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
        printf 'Error: invalid jailbox version stamp.\n' >&2
        return 1
    fi
    result=$token
}

jailbox_version() {
    local version
    read_jailbox_version version || return 1
    printf '%s\n' "$version"
}
