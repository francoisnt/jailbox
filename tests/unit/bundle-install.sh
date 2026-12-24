#!/bin/bash
# New runtime files must ship and install without a second inventory.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/release-platform.sh
source "$ROOT/tests/lib/release-platform.sh"
platform=$(test_release_platform)
asset="jailbox-latest-$platform.tar.gz"
tmp=$(mktemp -d)
# The installer canonicalizes its target, including macOS temporary paths.
tmp=$(cd "$tmp" && pwd -P)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/source"
cp -R "$ROOT/src" "$ROOT/scripts" "$ROOT/docs" "$tmp/source/"
cp "$ROOT/README.md" "$ROOT/LICENSE" "$ROOT/Containerfile" "$tmp/source/"
mkdir -p "$tmp/source/src/container/runtime/lib/jailbox"
printf 'future runtime dependency\n' > "$tmp/source/src/container/runtime/lib/jailbox/future.data"
bash "$tmp/source/scripts/build-tarball.sh" v9.8.7 > "$tmp/build.log" 2>&1
tar -xzf "$tmp/source/dist/jailbox-v9.8.7-$platform.tar.gz" -C "$tmp"
bundle=$tmp/jailbox-v9.8.7
cmp "$ROOT/LICENSE" "$bundle/LICENSE"
diff -r "$ROOT/docs" "$bundle/docs"
"$WRAPPER_TESTS" -test.run '^TestWrapperPrograms$' -- "$ROOT/src" dev
cmp "$tmp/source/src/container/runtime/lib/jailbox/future.data" "$bundle/container/runtime/lib/jailbox/future.data"
[[ ! -e "$bundle/ARCHITECTURE.md" && ! -e "$bundle/CONTRIBUTING.md" ]]
if grep -Eq 'ARCHITECTURE\.md|CONTRIBUTING\.md' "$bundle/README.md"; then exit 1; fi
export JAILBOX_INSTALL_DIR="$tmp/share/jailbox" JAILBOX_BIN_DIR="$tmp/bin"
installer_bash=bash
if [[ $(uname -s) == Darwin ]]; then installer_bash=/bin/bash; fi
python3 "$ROOT/scripts/lib/public_api.py" --check
"$ROOT/src/jailbox" --help > "$tmp/help"
grep -q 'reset .*Save needed home files first.*permanently delete all home contents.*sandbox Git clone' "$tmp/help"
grep -q 'init .*starter Containerfile' "$tmp/help"
grep -q -- '--clean .*Save work first.*home.*runtime state.*sandbox Git clone.*uncommitted work.*unpublished commits' "$tmp/help"
# An incomplete bundle must fail before creating either installation directory.
mv "$bundle/host" "$tmp/saved-host"
if "$installer_bash" "$bundle/install.sh" > "$tmp/install.log" 2>&1; then exit 1; fi
grep -Fq 'installer bundle is missing required directory: host' "$tmp/install.log"
[[ ! -e "$tmp/share" && ! -e "$tmp/bin" ]]
mv "$tmp/saved-host" "$bundle/host"
for mask in 0022 0002; do
    (umask "$mask"; "$installer_bash" "$bundle/install.sh" > "$tmp/install.log" 2>&1)
    [[ -L "$JAILBOX_BIN_DIR/git-remote-jailbox" && $(readlink "$JAILBOX_BIN_DIR/git-remote-jailbox") == "$JAILBOX_INSTALL_DIR/libexec/jailbox-core" ]]
    [[ -L "$JAILBOX_BIN_DIR/jailcore" ]]
    "$JAILBOX_BIN_DIR/jailcore" config-schema > "$tmp/core-schema"
    mv "$JAILBOX_INSTALL_DIR/libexec/jailbox" "$tmp/frontend"
    "$JAILBOX_BIN_DIR/jailcore" config-schema > "$tmp/standalone"
    cmp "$tmp/core-schema" "$tmp/standalone"
    mv "$tmp/frontend" "$JAILBOX_INSTALL_DIR/libexec/jailbox"
    cmp "$bundle/container/runtime/lib/jailbox/future.data" "$JAILBOX_INSTALL_DIR/container/runtime/lib/jailbox/future.data"
    cmp "$bundle/README.md" "$JAILBOX_INSTALL_DIR/README.md"
    diff -r "$bundle/docs" "$JAILBOX_INSTALL_DIR/docs"
    cmp "$ROOT/LICENSE" "$JAILBOX_INSTALL_DIR/LICENSE"
    [[ ! -e "$JAILBOX_INSTALL_DIR/ARCHITECTURE.md" && ! -e "$JAILBOX_INSTALL_DIR/CONTRIBUTING.md" ]]
    "$JAILBOX_BIN_DIR/jailbox" --help > "$tmp/installed-help"
    cmp "$tmp/help" "$tmp/installed-help"
    mkdir "$tmp/project-$mask"
    (cd "$tmp/project-$mask"; umask "$mask"; "$JAILBOX_BIN_DIR/jailbox" init)
    cmp "$ROOT/src/host/frontend/jailbox.conf.template" "$tmp/project-$mask/jailbox.conf"
done
python3 "$ROOT/tests/lib/image_guide.py" "$ROOT" "$JAILBOX_INSTALL_DIR"
"$WRAPPER_TESTS" -test.run '^TestWrapperPrograms$' -- "$JAILBOX_INSTALL_DIR" 9.8.7
# Checkout installation builds missing programs; a failed build must leave
# the previous release intact. Portable tests model Podman with local Go,
# and the real container build is exercised separately in runtime.
rm -rf "$tmp/source/src/libexec"
mkdir "$tmp/build-tools" "$tmp/failing-build-tools"
# A checkout needs sort -z even to decide whether to rebuild. Reject
# unsorted output and a failed sort that printed plausible records.
for body in 'cat' 'printf "a\\0b\\0"; exit 42'; do
    printf '#!/bin/sh\n%s\n' "$body" > "$tmp/build-tools/sort"
    chmod 755 "$tmp/build-tools/sort"
    if PATH="$tmp/build-tools:$PATH" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1; then exit 1; fi
    grep -Fq 'sort -z' "$tmp/install.log"
    grep -Fq 'PATH' "$tmp/install.log"
    [[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.7' && ! -e "$tmp/source/src/libexec" ]]
    cmp "$bundle/jailcore" "$JAILBOX_BIN_DIR/jailcore"
done
rm "$tmp/build-tools/sort"
cp "$ROOT/tests/fixtures/go-build-podman.sh" "$tmp/build-tools/podman"
printf '#!/bin/bash\nexit 42\n' > "$tmp/failing-build-tools/go"
chmod 755 "$tmp/build-tools/podman" "$tmp/failing-build-tools/go"
if PATH="$tmp/failing-build-tools:$tmp/build-tools:$PATH" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1; then exit 1; fi
grep -Fq 'could not build the checkout programs' "$tmp/install.log"
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.7' ]]
[[ ! -e "$tmp/source/src/libexec/jailbox-core" ]]
SHELL=/bin/bash PATH="$tmp/build-tools:$PATH" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
[[ -x "$JAILBOX_INSTALL_DIR/libexec/jailbox-core" && -x "$JAILBOX_INSTALL_DIR/libexec/jailbox" ]]
[[ ! -e "$JAILBOX_INSTALL_DIR/host/frontend/cmd" ]]
[[ -f "$tmp/source/src/libexec/.build-fingerprint" && ! -e "$JAILBOX_INSTALL_DIR/libexec/.build-fingerprint" ]]
# A changed source invalidates a checkout build even when the old binaries
# exist. The failed rebuild must not replace the previous installation.
printf 'changed runtime dependency\n' > "$tmp/source/src/container/runtime/lib/jailbox/future.data"
if PATH="$tmp/failing-build-tools:$tmp/build-tools:$PATH" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/stale.log" 2>&1; then exit 1; fi
grep -Fq 'could not build the checkout programs' "$tmp/stale.log"
grep -Fxq 'future runtime dependency' "$JAILBOX_INSTALL_DIR/container/runtime/lib/jailbox/future.data"
printf 'future runtime dependency\n' > "$tmp/source/src/container/runtime/lib/jailbox/future.data"
touch "$tmp/source/src/libexec/jailbox-review"
# Restoring the source makes the previous complete build current again.
PATH="$tmp/failing-build-tools:$tmp/build-tools:$PATH" SHELL=/bin/bash "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
[[ ! -e "$JAILBOX_INSTALL_DIR/libexec/jailbox-review" ]]
grep -Fq 'Checkout programs are up to date.'  "$tmp/install.log"
# A command directory outside PATH gets a working, shell-specific fix that
# also names the Git review helper; one already on PATH gets no note.
grep -Fq "Note: $JAILBOX_BIN_DIR is not in PATH." "$tmp/install.log"
grep -Fq 'git-remote-jailbox' "$tmp/install.log"
path_line=$(sed -n 's/^  \(export PATH=.*\)$/\1/p' "$tmp/install.log")
[[ -n "$path_line" ]]
(eval "$path_line"; [[ $(type -P git-remote-jailbox) == "$JAILBOX_BIN_DIR/git-remote-jailbox" ]])
SHELL=/usr/bin/zsh "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
grep -Fq "add this line to $HOME/.zshrc" "$tmp/install.log"
SHELL=/usr/bin/fish "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
grep -Fq "  fish_add_path $JAILBOX_BIN_DIR" "$tmp/install.log"
if grep -Fq 'export PATH=' "$tmp/install.log"; then exit 1; fi
SHELL=/usr/bin/nu "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
grep -Fq "Add $JAILBOX_BIN_DIR to PATH using your shell's configuration" "$tmp/install.log"
if grep -Eq 'export PATH=|fish_add_path' "$tmp/install.log"; then exit 1; fi
PATH="$JAILBOX_BIN_DIR:$PATH" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/install.log" 2>&1
if grep -Fq 'not in PATH' "$tmp/install.log"; then exit 1; fi
[[ -x "$JAILBOX_INSTALL_DIR/libexec/linux-amd64/jailbox-container" && ! -e "$JAILBOX_INSTALL_DIR/libexec/native" ]]
cmp "$ROOT/LICENSE" "$JAILBOX_INSTALL_DIR/LICENSE"
# Source checkout installation includes the same guides.
diff -r "$ROOT/docs" "$JAILBOX_INSTALL_DIR/docs"
# Save an older published installer, then advance the latest release assets.
# Streaming that saved script must retain its release even from a local source bundle.
mkdir "$tmp/download-tools"
cp "$ROOT/tests/fixtures/release-installer/curl.sh" "$tmp/download-tools/curl"
chmod 755 "$tmp/download-tools/curl"
cp -R "$tmp/source/dist" "$tmp/older-release"
export INSTALLER_PINNED_ASSETS="$tmp/older-release"
export INSTALLER_ASSETS="$tmp/source/dist" INSTALLER_REQUESTS="$tmp/requests"
bash "$tmp/source/scripts/build-tarball.sh" v9.8.8 > "$tmp/build.log" 2>&1
grep -Fxq 'RELEASE_VERSION=""' "$tmp/source/src/install.sh"
cmp "$bundle/install.sh" "$INSTALLER_PINNED_ASSETS/install.sh"
unset JAILBOX_RELEASE_BASE_URL
for mask in 0022 0002; do
    : > "$INSTALLER_REQUESTS"
    (cd "$tmp/source/src"; umask "$mask"
        cat "$INSTALLER_PINNED_ASSETS/install.sh" | PATH="$tmp/download-tools:$PATH" "$installer_bash" > "$tmp/install.log" 2>&1)
    [[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.7' ]]
    cmp "$INSTALLER_PINNED_ASSETS/install.sh" "$JAILBOX_INSTALL_DIR/install.sh"
    diff -r "$ROOT/docs" "$JAILBOX_INSTALL_DIR/docs"
    printf '%s\n' \
        "https://github.com/francoisnt/jailbox/releases/download/v9.8.7/$asset" \
        'https://github.com/francoisnt/jailbox/releases/download/v9.8.7/SHA256SUMS' > "$tmp/expected-requests"
    cmp "$tmp/expected-requests" "$INSTALLER_REQUESTS"
done
# A newly fetched installer selects its own newer release.
: > "$INSTALLER_REQUESTS"
cat "$INSTALLER_ASSETS/install.sh" | PATH="$tmp/download-tools:$PATH" "$installer_bash" > "$tmp/install.log" 2>&1
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.8' ]]
printf '%s\n' \
    "https://github.com/francoisnt/jailbox/releases/download/v9.8.8/$asset" \
    'https://github.com/francoisnt/jailbox/releases/download/v9.8.8/SHA256SUMS' > "$tmp/expected-requests"
cmp "$tmp/expected-requests" "$INSTALLER_REQUESTS"
# A saved installer run inside a project with its own VERSION file,
# container/ and host/ directories still downloads its release instead of
# treating the project as a local bundle.
mkdir -p "$tmp/saved-project/container" "$tmp/saved-project/host"
printf '9.8.7\n' > "$tmp/saved-project/VERSION"
cp "$INSTALLER_ASSETS/install.sh" "$tmp/saved-project/install.sh"
: > "$INSTALLER_REQUESTS"
(cd "$tmp/saved-project" && PATH="$tmp/download-tools:$PATH" "$installer_bash" install.sh > "$tmp/install.log" 2>&1)
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.8' ]]
cmp "$tmp/expected-requests" "$INSTALLER_REQUESTS"
# A corrupt download must fail before replacing the installed release.
printf 'corrupt\n' >> "$INSTALLER_ASSETS/$asset"
if cat "$INSTALLER_ASSETS/install.sh" | PATH="$tmp/download-tools:$PATH" "$installer_bash" > "$tmp/install.log" 2>&1; then exit 1; fi
grep -Fq "checksum verification failed for $asset" "$tmp/install.log"
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.8' ]]
# Explicit pinning selects the old release's alias and checksum file together.
: > "$INSTALLER_REQUESTS"
cat "$INSTALLER_ASSETS/install.sh" | PATH="$tmp/download-tools:$PATH" \
    JAILBOX_RELEASE_BASE_URL=https://github.com/francoisnt/jailbox/releases/download/v9.8.7 \
    "$installer_bash" > "$tmp/install.log" 2>&1
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.7' ]]
printf '%s\n' \
    "https://github.com/francoisnt/jailbox/releases/download/v9.8.7/$asset" \
    'https://github.com/francoisnt/jailbox/releases/download/v9.8.7/SHA256SUMS' > "$tmp/expected-requests"
cmp "$tmp/expected-requests" "$INSTALLER_REQUESTS"
# Unsupported platforms fail before making any request or replacing a release.
cat > "$tmp/download-tools/uname" <<'STUB'
#!/bin/bash
case "$1" in -s) printf '%s\n' "$TEST_OS" ;; -m) printf '%s\n' "$TEST_ARCH" ;; esac
STUB
chmod 755 "$tmp/download-tools/uname"
for scenario in 'FreeBSD x86_64' 'Linux riscv64'; do
    read -r TEST_OS TEST_ARCH <<< "$scenario"
    : > "$INSTALLER_REQUESTS"
    if cat "$INSTALLER_PINNED_ASSETS/install.sh" | PATH="$tmp/download-tools:$PATH" TEST_OS="$TEST_OS" TEST_ARCH="$TEST_ARCH" "$installer_bash" > "$tmp/out" 2>&1; then
        exit 1
    fi
    grep -Fq 'unsupported host' "$tmp/out"
    [[ ! -s "$INSTALLER_REQUESTS" ]]
done
rm "$tmp/download-tools/uname"
# Restore the versioned installation for the failure checks below.
"$installer_bash" "$bundle/install.sh" > "$tmp/install.log" 2>&1
printf 'keep\n' > "$JAILBOX_INSTALL_DIR/preserved"
# Simulate a copy that writes partial output before failing. Neither that output
# nor an empty staging directory may replace the previous installation.
mkdir "$tmp/tools"
cat > "$tmp/tools/cp" <<'STUB'
#!/bin/bash
printf 'partial\n' > "${@: -1}/partial"
exit 42
STUB
chmod 755 "$tmp/tools/cp"
if PATH="$tmp/tools:$PATH" "$installer_bash" "$bundle/install.sh" > "$tmp/out" 2>&1; then exit 1; fi
grep -Fq 'could not copy installer bundle' "$tmp/out"
assert_preserved_install() {
    [[ $(cat "$JAILBOX_INSTALL_DIR/preserved") == keep && ! -e "$JAILBOX_INSTALL_DIR/partial" ]]
    [[ $("$JAILBOX_BIN_DIR/jailbox" --version) == 'jailbox 9.8.7' ]]
    [[ -z $(find "$tmp/share" -maxdepth 1 -name '.jailbox.install.*' -print) ]]
}
assert_preserved_install
rm "$tmp/tools/cp"

# Fail after moving the old bundle aside, then after replacing it while
# publishing a command in a new bin directory.
cat > "$tmp/tools/mv" <<'STUB'
#!/bin/bash
if [[ -f "$1/.jailbox-install" && ! -e "$1/preserved" ]]; then
    exit 23
fi
exec /bin/mv "$@"
STUB
cat > "$tmp/tools/ln" <<'STUB'
#!/bin/bash
case "${@: -1}" in */git-remote-jailbox|*/jailcore|*/new/jailbox) exec /bin/ln "$@" ;; esac
exit 24
STUB
chmod 755 "$tmp/tools/mv" "$tmp/tools/ln"
for mask in 0022 0002; do
    if (umask "$mask"; PATH="$tmp/tools:$PATH" "$installer_bash" "$tmp/source/src/install.sh") > "$tmp/out" 2>&1; then
        exit 1
    fi
    grep -Fq 'could not publish the installation' "$tmp/out"
    assert_preserved_install
done
rm "$tmp/tools/mv"
for mask in 0022 0002; do
    if (umask "$mask"; PATH="$tmp/tools:$PATH" JAILBOX_BIN_DIR="$tmp/alternate-bin" \
        "$installer_bash" "$tmp/source/src/install.sh") > "$tmp/out" 2>&1; then
        exit 1
    fi
    grep -Fq 'could not publish the jailbox command' "$tmp/out"
    [[ ! -L "$tmp/alternate-bin/jailbox" ]]
    [[ ! -L "$tmp/alternate-bin/jailcore" ]]
    [[ ! -L "$tmp/alternate-bin/git-remote-jailbox" ]]
    assert_preserved_install
done
ln -s "$tmp/user-owned-helper" "$tmp/alternate-bin/git-remote-jailbox"
if JAILBOX_BIN_DIR="$tmp/alternate-bin" "$installer_bash" "$tmp/source/src/install.sh" > "$tmp/out" 2>&1; then exit 1; fi
grep -Fq 'not an owned jailbox Git review command' "$tmp/out"
[[ $(readlink "$tmp/alternate-bin/git-remote-jailbox") == "$tmp/user-owned-helper" ]]
assert_preserved_install
echo 'PASS: recursive packaging/installation and preservation after failed updates'
