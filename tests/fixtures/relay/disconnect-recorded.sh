#!/bin/sh
# Stop only the fixture process recorded by disconnect-client.sh.
set -eu
read -r pid start < /tmp/jailbox-relay-disconnect/pid
case "$pid" in ''|*[!0-9]*) exit 1;; esac
case "$start" in ''|*[!0-9]*) exit 1;; esac
test "$pid" -gt 1
test "$(readlink "/proc/$pid/exe")" = /usr/local/lib/jailbox/jailbox-container
actual=$(awk '{print $22}' "/proc/$pid/stat")
test "$actual" = "$start"
kill -KILL "$pid"
