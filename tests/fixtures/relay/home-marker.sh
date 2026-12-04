#!/bin/sh
# The case selects the marker by replacing this one fixture value, not by
# changing the setup script's execution environment.
set -eu
test "$PWD" = /home/jailbox/project
printf committed-input > "$HOME/relay-marker"
