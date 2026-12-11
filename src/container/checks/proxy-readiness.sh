#!/bin/sh
# Run in the proxy sidecar. stdin is the packaged route-check awk program.
if ! awk -f - /proc/net/route >/dev/null; then
    printf 'route-failed\n'
    exit 0
fi
printf 'route-ok\n'
if ! response=$(printf 'GET http://%s/ HTTP/1.0\r\nHost: %s\r\n\r\n' "$2" "$2" | nc -w 5 "$1" 8888); then
    printf 'probe-failed\n'
    exit 0
fi
case "$response" in
    HTTP/1.[01]' 403 '*) printf 'denied\n' ;;
    *) printf 'allowlist-failed\n' ;;
esac
