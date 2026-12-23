#!/bin/bash
# Install an already validated platform archive on its native host.
set -euo pipefail
[[ $# = 3 ]] || exit 2
dist=$1 version=$2 platform=$3
tmp=$(mktemp -d)
# The installer canonicalizes its target, including macOS temporary paths.
tmp=$(cd "$tmp" && pwd -P)
trap 'rm -rf -- "$tmp"' EXIT
tar -xzf "$dist/jailbox-$version-$platform.tar.gz" -C "$tmp"
export JAILBOX_INSTALL_DIR="$tmp/share/jailbox" JAILBOX_BIN_DIR="$tmp/bin"
/bin/bash "$tmp/jailbox-$version/install.sh"
[[ $("$tmp/bin/jailbox" --version) = "jailbox ${version#v}" ]]
"$tmp/bin/jailcore" config-schema >/dev/null
[[ -L "$JAILBOX_BIN_DIR/git-remote-jailbox" && $(readlink "$JAILBOX_BIN_DIR/git-remote-jailbox") == "$JAILBOX_INSTALL_DIR/libexec/jailbox-core" ]]
[[ $("$tmp/bin/jailcore" --version) = "jailbox ${version#v}" ]]
if "$JAILBOX_INSTALL_DIR/libexec/jailbox-core" "${version#v}" resource ssh-instructions /unused fixture >/dev/null 2>&1; then
    echo 'Release exposes test resource operations' >&2
    exit 1
fi
for arch in amd64 arm64; do
    [[ -x "$JAILBOX_INSTALL_DIR/libexec/linux-$arch/jailbox-container" ]]
done
/bin/bash "$JAILBOX_INSTALL_DIR/install.sh" --uninstall
[[ ! -e "$JAILBOX_INSTALL_DIR" && ! -e "$tmp/bin/jailbox" ]]
[[ ! -L "$tmp/bin/jailcore" ]]
[[ ! -L "$tmp/bin/git-remote-jailbox" ]]
