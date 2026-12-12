#!/bin/bash
# Exercise the real host relay and review integration with Git 2.34.
# Install only into an operation-owned directory on the CI runner.
set -euo pipefail
ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
fixture=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/jailbox-minimum-git.XXXXXXXX")
trap 'rm -rf "$fixture"' EXIT
version=2.34.0
archive="git-$version.tar.xz"
# kernel.org's published SHA-256 for the exact Git 2.34.0 archive.
checksum=fd6cb9b26665794c61f9ca917dcf00e7c19b0c02be575ad6ba9354fa6962411f
cd "$fixture"
curl -fsSL --retry 3 --connect-timeout 20 --max-time 180 \
    "https://www.kernel.org/pub/software/scm/git/$archive" -o "$archive"
printf '%s  %s\n' "$checksum" "$archive" | sha256sum -c -
tar -xJf "$archive"
cd "git-$version"
make -j2 prefix="$fixture/install" NO_GETTEXT=YesPlease NO_TCLTK=YesPlease all
make -j2 prefix="$fixture/install" NO_GETTEXT=YesPlease NO_TCLTK=YesPlease install
export PATH="$fixture/install/bin:$PATH"
[[ $(git --version) = "git version $version" ]]
git --version
cd "$ROOT_DIR/src"
CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off go test -mod=readonly -count=1 ./host/core/internal/gitrelay
CGO_ENABLED=0 GOTOOLCHAIN=local GOWORK=off go test -mod=readonly -count=1 \
    -run 'TestIntegration|TestReviewStreamsMergeEditorOutput' ./host/frontend/cmd/jailbox-review
