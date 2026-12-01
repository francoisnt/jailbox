#!/bin/bash
# Exercise installing a checkout with real Podman and no usable host Go.
# Keep the gate's controlled native binaries and the user's installation intact.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd -P)
# shellcheck source=scripts/build-programs.sh
source "$ROOT/scripts/build-programs.sh"
fixture=$(mktemp -d "${TMPDIR:-/tmp}/jailbox-build-checkout.XXXXXXXX")
trap 'rm -rf -- "$fixture"' EXIT

mkdir "$fixture/checkout" "$fixture/no-host-go"
build_inputs "$ROOT" > "$fixture/inputs"
(cd "$ROOT" && tar -cf - --null -T "$fixture/inputs") |
    tar -xf - -C "$fixture/checkout"
cp -R "$ROOT/README.md" "$ROOT/LICENSE" "$ROOT/docs" "$fixture/checkout/"
printf '#!/bin/bash\nprintf "Unexpected host Go invocation\\n" >&2\nexit 42\n' > "$fixture/no-host-go/go"
chmod 755 "$fixture/no-host-go/go"
export JAILBOX_INSTALL_DIR="$fixture/install/jailbox" JAILBOX_BIN_DIR="$fixture/bin"
export PATH="$fixture/no-host-go:$PATH"

bash "$fixture/checkout/src/install.sh"
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) = 'jailbox dev' ]]
[[ -x "$JAILBOX_INSTALL_DIR/libexec/linux-amd64/jailbox-container" &&
    -x "$JAILBOX_INSTALL_DIR/libexec/linux-arm64/jailbox-container" &&
    -L "$JAILBOX_BIN_DIR/git-remote-jailbox" ]]
[[ -f "$fixture/checkout/src/libexec/.build-fingerprint" &&
    ! -e "$JAILBOX_INSTALL_DIR/libexec/.build-fingerprint" ]]

# A second installation must not need access to either build tool.
cp "$fixture/no-host-go/go" "$fixture/no-host-go/podman"
bash "$fixture/checkout/src/install.sh" > "$fixture/reinstall.log"
grep -Fq 'Checkout programs are up to date.' "$fixture/reinstall.log"
[[ $("$JAILBOX_BIN_DIR/jailbox" --version) = 'jailbox dev' ]]
printf 'PASS: checkout installation with real Podman and no host Go\n'
