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
for command in up validate; do
    if JAILBOX_CONFIG_HOST_COMMAND_POLICY=missing launch "$command" > "$FIXTURE/output" 2>&1; then exit 1; fi
    grep -Fq 'HOST_COMMAND_POLICY requires an inactive Git relay' "$FIXTURE/output"
done
# A new relay launch must refuse the reserved host remote before building
# images or creating runtime resources.
git -C "$project" remote add jailbox-check "$FIXTURE/upstream"
before=$(snapshot)
: > "$CONVERGENCE_LOG"
for command in up validate; do
    if launch "$command" > "$FIXTURE/output" 2>&1; then exit 1; fi
    grep -Fxq 'Error: Git relay: a host Git remote already uses jailbox-check; rename it and retry' "$FIXTURE/output"
    if grep -Fq "Run 'jailbox stop'" "$FIXTURE/output"; then exit 1; fi
done
assert_no_mutation
[[ ! -s "$CONVERGENCE_LOG" ]]
git -C "$project" remote remove jailbox-check
# A sandbox collision is discovered after the image builds and runtime setup.
# Exercise the real launch rollback with a replaced wrapper tag and a new
# project development tag. Other configuration errors keep the built tags.
(
    export CONVERGENCE_TRACK_IMAGE_TAGS=true JAILBOX_CONFIG_DEV_IMAGE=
    printf 'FROM localhost/convergence\n' > "$project/Containerfile"
    old_wrapper=$(printf '%064d' 3)
    printf '%s\n' "$old_wrapper" > "$CONVERGENCE_ENGINE/image.$PREFIX-image"
    before=$(snapshot)
    : > "$CONVERGENCE_LOG"
    CONVERGENCE_GIT_CONFIG_STATUS=3 expect_failure 'a sandbox Git remote already uses jailbox-check'
    grep -Fxq "On the host, open '$XDG_STATE_HOME/jailbox/projects/$HASH/git-relay/clone/.git/config' in a text editor." "$FIXTURE/output"
    grep -Fq 'Rename or remove the [remote "jailbox-check"] section' "$FIXTURE/output"
    grep -Fq 'included Git config file that defines it' "$FIXTURE/output"
    grep -Fxq "Then run 'jailbox up' again." "$FIXTURE/output"
    if grep -Fq "Run 'jailbox stop'" "$FIXTURE/output"; then exit 1; fi
    if ! grep -Fxq 'git-config' "$CONVERGENCE_LOG" ||
        ! grep -Fxq "image tag $old_wrapper localhost/$PREFIX-image:latest" "$CONVERGENCE_LOG" ||
        ! grep -Fxq "image untag $CONVERGENCE_IMAGE localhost/$PREFIX-dev:latest" "$CONVERGENCE_LOG" ||
        [[ $(snapshot) != "$before" ]]; then
        cat "$FIXTURE/stdout" "$FIXTURE/output" "$CONVERGENCE_LOG"
        exit 1
    fi

    status=0
    CONVERGENCE_GIT_CONFIG_STATUS=3 CONVERGENCE_FAIL_RESTORE_TAG="localhost/$PREFIX-image:latest" \
        launch up > "$FIXTURE/stdout" 2> "$FIXTURE/output" || status=$?
    [[ "$status" = 1 && ! -e "$CONVERGENCE_ENGINE/image.$PREFIX-dev" ]]
    grep -Fq 'a sandbox Git remote already uses jailbox-check' "$FIXTURE/output"
    grep -Fq "rollback could not restore project image tag 'localhost/$PREFIX-image:latest'" "$FIXTURE/output"

    : > "$CONVERGENCE_LOG"
    CONVERGENCE_GIT_CONFIG_STATUS=1 expect_failure 'could not synchronize sandbox Git remotes'
    grep -Fxq 'git-config' "$CONVERGENCE_LOG"
    [[ $(cat "$CONVERGENCE_ENGINE/image.$PREFIX-image") = "$CONVERGENCE_IMAGE" ]]
    [[ $(cat "$CONVERGENCE_ENGINE/image.$PREFIX-dev") = "$CONVERGENCE_IMAGE" ]]
    if grep -Eq '^image (tag|untag) ' "$CONVERGENCE_LOG"; then exit 1; fi
)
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
printf 'PASS: Git launch validation, initial launch and reuse, and forwarding mode restrictions\n'
