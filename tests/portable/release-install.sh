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
# Exercise Apple's utilities on macOS even when CI puts GNU tools first.
# On Linux expose only the installer tools and an incompatible sort.
if [[ $(uname -s) == Darwin ]]; then
    export PATH=/usr/bin:/bin:/usr/sbin:/sbin
else
    mkdir "$tmp/tools"
    for tool in basename cat chmod cp dirname find ln mkdir mktemp mv readlink rm uname; do
        ln -s "$(type -P "$tool")" "$tmp/tools/$tool"
    done
    ln -s "$(type -P false)" "$tmp/tools/sort"
    export PATH="$tmp/tools"
fi
export HOME="$tmp/home" XDG_STATE_HOME="$tmp/state"
mkdir "$HOME" "$tmp/project"
export JAILBOX_INSTALL_DIR="$tmp/share/jailbox" JAILBOX_BIN_DIR="$tmp/bin"
/bin/bash "$tmp/jailbox-$version/install.sh"
printf 'old\n' > "$JAILBOX_INSTALL_DIR/previous"
/bin/bash "$tmp/jailbox-$version/install.sh"
[[ ! -e "$JAILBOX_INSTALL_DIR/previous" ]]
(cd "$tmp/project" && JAILBOX_CONFIG_DEV_IMAGE=example.invalid/dev "$tmp/bin/jailcore" validate)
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
