#!/bin/bash
set -euo pipefail

# Send the Host header verbatim. HTTP clients can normalize the request.
proxy=${HTTP_PROXY#http://}
check_target() {
    local reply
    exec 3<>"/dev/tcp/${proxy%:*}/${proxy##*:}"
    printf '%s / HTTP/1.1\r\nHost: %s\r\nConnection: close\r\n\r\n' "$1" "$2" >&3
    IFS= read -r -t 10 reply <&3
    exec 3>&-
    if [[ "$reply" != "HTTP/1.1 $3"$'\r' ]]; then
        printf 'Expected %s for %q, got %q\n' "$3" "$2" "$reply" >&2
        exit 1
    fi
}

check_target GET example.com:8080 '403 Filtered'
# A failed direct lookup of .invalid gives 500, never this upstream refusal.
refusal='502 Unable to connect to upstream proxy'
check_target GET example.com/x.invalid:8080 "$refusal"
check_target GET $'example.com\n x.invalid' "$refusal"
check_target connect example.com/x.invalid:443 "$refusal"
