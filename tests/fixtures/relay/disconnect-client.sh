#!/bin/sh
# The fixture records its own identity, then becomes the ordinary relay client.
set -eu
umask 077
start=$(awk '{print $22}' "/proc/$$/stat")
test -n "$start"
printf '%s %s\n' "$$" "$start" > /tmp/jailbox-relay-disconnect/pid
exec /usr/local/lib/jailbox/jailbox-container dev git origin "$1"
