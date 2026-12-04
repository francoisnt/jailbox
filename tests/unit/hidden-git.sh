#!/bin/bash
# Hidden launch inputs are checked before engine convergence, even on reuse.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/convergence-fixture.sh
source "$ROOT/tests/lib/convergence-fixture.sh"
project="$FIXTURE/project"
export XDG_CONFIG_HOME="$FIXTURE/xdg"
git -C "$project" init -q -b main
printf 'private\nabsent/\n' > "$project/.gitignore"
printf fixture > "$project/tracked"
git -C "$project" add tracked
git -C "$project" commit -qm baseline
printf host > "$project/private"
export JAILBOX_CONFIG_GIT_RELAY=off JAILBOX_CONFIG_HIDDEN_PATHS_0=private
printf '' > "$project/.gitignore"
expect_failure 'not ignored by Git'
[[ ! -e "$CONVERGENCE_LOG" ]]
printf 'private\nabsent/\n' > "$project/.gitignore"
launch validate
expect_success
before=$(snapshot)
printf '' > "$project/.gitignore"
expect_failure 'not ignored by Git'
if launch validate > "$FIXTURE/output" 2>&1; then exit 1; fi
grep -Fq 'not ignored by Git' "$FIXTURE/output"
[[ $(snapshot) = "$before" ]]
printf 'private\nabsent/\n' > "$project/.gitignore"
expect_success
podman stop "$PREFIX"
before=$(snapshot)
printf '' > "$project/.gitignore"
expect_failure 'not ignored by Git'
[[ $(snapshot) = "$before" ]]
printf 'private\nabsent/\n' > "$project/.gitignore"
launch stop
JAILBOX_CONFIG_HIDDEN_PATHS_0=absent expect_failure 'path does not exist'
export JAILBOX_CONFIG_GIT_RELAY=hold JAILBOX_CONFIG_HIDDEN_PATHS_0=absent
launch validate
printf '' > "$project/.gitignore"
expect_failure 'not ignored by Git'
if launch validate > "$FIXTURE/output" 2>&1; then exit 1; fi
grep -Fq 'not ignored by Git' "$FIXTURE/output"
printf 'private\nabsent/\n' > "$project/.gitignore"
# The clone's metadata needs ordinary writable access regardless of hiding.
if JAILBOX_CONFIG_READONLY_PATHS_0=.git/config launch validate > "$FIXTURE/output" 2>&1; then exit 1; fi
grep -Fq 'Git relay needs writable clone .git/config' "$FIXTURE/output"
for command in up up-maintain validate; do
    if JAILBOX_CONFIG_HOST_COMMAND_POLICY=missing launch "$command" > "$FIXTURE/output" 2>&1; then exit 1; fi
    grep -Fq 'HOST_COMMAND_POLICY requires an inactive Git relay' "$FIXTURE/output"
done
# Empty lists skip the helper. Nonempty lists pass the project, selected
# executable (if any), and unchanged paths to the Go inspection.
(
    # shellcheck source=tests/lib/core.sh
    source "$ROOT/tests/lib/core.sh" "$ROOT/src"
    PROJECT_DIR="$project"
    core_tool() { return 42; }
    HIDDEN_PATHS=()
    validate_hidden_git_paths
    calls=0
    core_tool() {
        [[ "$#" = 5 && "$1" = git-hidden && "$2" = "$project" &&
            "$3" = "${GIT_RELAY_GIT:-}" && "$4" = private && "$5" = 'space name' ]] || return 1
        calls=$((calls + 1))
    }
    HIDDEN_PATHS=(private 'space name')
    GIT_RELAY_GIT=''
    validate_hidden_git_paths
    GIT_RELAY_GIT=/fixture/git
    validate_hidden_git_paths
    [[ "$calls" = 2 ]]
)
printf 'PASS: hidden Git validation, initial launch and reuse, and forwarding mode restrictions\n'
