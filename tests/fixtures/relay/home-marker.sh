#!/bin/sh
# The case selects the marker by replacing this one fixture value, not by
# changing the setup script's execution environment.
set -eu
test "$PWD" = /home/jailbox/project
printf committed-input > "$HOME/relay-marker"
if IFS= read -r name; then
    IFS= read -r email
    git config --global user.name "$name"
    git config --global user.email "$email"
else
    git config --global user.name 'Agent'
    git config --global user.email agent@example.invalid
fi
