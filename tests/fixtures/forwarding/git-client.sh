#!/bin/bash
set -euo pipefail

# This is a disposable client repository, without access to real user Git
# configuration or credentials. The ext helper is authorized by the fixture's
# ordinary host command policy, not by the client's Git config.
for key in "${!GIT_@}"; do unset "$key"; done
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
git -c init.templateDir= init -q -b initial
git config user.name Fixture
git config user.email fixture@example.invalid
git config core.hooksPath /dev/null
git config protocol.ext.allow always
git remote add origin 'ext::git-transfer-fixture %S'
git fetch origin
git checkout -q -b transfer origin/main
dd if=/dev/urandom of=sandbox.bin bs=1048576 count=4 status=none
git add sandbox.bin
git commit -qm 'sandbox binary'
git push -u origin transfer
test "$(git rev-parse --abbrev-ref '@{upstream}')" = origin/transfer
