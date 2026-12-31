#!/bin/sh
set -eu
test "$#" = 0
test "$(id -un)" = jailbox
test "$HOME" = /home/jailbox
test "$PWD" = /home/jailbox/project
test -n "${HTTPS_PROXY:-}"
test -z "${JAILBOX_TEST_SETUP_HOST_SESSION:-}"
test ! -e ./setup-home.sh && test ! -e ./setup-input.sh
umask 077
cat > "$HOME/setup-input"
