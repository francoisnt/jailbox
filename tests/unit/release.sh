#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/scripts" "$tmp/src"
cp "$ROOT/scripts/"{release,select-release-request}.sh "$tmp/scripts/"
cp -R "$ROOT/scripts/lib" "$tmp/scripts/"
mkdir -p "$tmp/src/internal/cmd"
cp "$ROOT/src/go.mod" "$tmp/src/"
cp -R "$ROOT/src/internal/configapi" "$tmp/src/internal/"
cp -R "$ROOT/src/internal/cmd/apidiff" "$tmp/src/internal/cmd/"
api=src/internal/configapi/api.go
git -C "$tmp" init -q
git -C "$tmp" config user.name test
git -C "$tmp" config user.email test@example.invalid
git -C "$tmp" add scripts src
git -C "$tmp" commit -qm baseline
baseline=$(git -C "$tmp" rev-parse HEAD)

commit_api() { git -C "$tmp" commit -qam "$1"; }

assert_version() {
    local expected=$1 actual
    shift
    actual=$(bash "$tmp/scripts/release.sh" --print-version "$@" < /dev/null)
    [[ "$actual" == "$expected" ]] || { echo "Expected $expected, got $actual" >&2; exit 1; }
}
reject() {
    if "$@" > "$tmp/out" 2> "$tmp/err"; then
        echo "Expected refusal: $*" >&2
        exit 1
    fi
    [[ ! -s "$tmp/out" && -s "$tmp/err" ]]
}

help=$(bash "$tmp/scripts/release.sh" --help)
grep -Fq 'Use --yes to skip the bump prompt for unattended previews' <<< "$help"

assert_version v0.1.0
assert_version v1.0.0 --bump major
assert_version v1.0.0 --first-major
git -C "$tmp" tag v0.8.2
assert_version v0.8.3
assert_version v0.9.0 --bump minor
assert_version v1.0.0 --bump major
assert_version v0.8.3 --bump patch
assert_version v0.8.3 --yes
reject bash "$tmp/scripts/release.sh" --print-version --bump invalid
reject bash "$tmp/scripts/release.sh" --print-version --bump
reject bash "$tmp/scripts/release.sh" --print-version --bump minor --first-major
reject bash "$tmp/scripts/release.sh" --print-version --first-major --bump major

# Additions stay patch before 1.0; removals dominate simultaneous additions.
sed '/{"DEV_IMAGE",/a\
    {"ADDED", "scalar", "machine", ""},
' "$tmp/$api" > "$tmp/api"
cp "$tmp/api" "$tmp/$api"
commit_api 'Add configuration key'
assert_version v0.8.3
sed '/{"DEV_IMAGE",/d' "$tmp/api" > "$tmp/$api"
commit_api 'Remove configuration key'
assert_version v0.9.0 --bump patch
assert_version v0.9.0 --bump minor

git -C "$tmp" show "$baseline:$api" > "$tmp/$api"
commit_api 'Restore baseline API'
for level in patch minor major; do
    case "$level" in
        patch) expected=v0.8.3 ;;
        minor) expected=v0.9.0 ;;
        major) expected=v1.0.0 ;;
    esac
    tag="release-request-bump-$level"
    [[ "$tag" != v[0-9]*.[0-9]*.[0-9]* ]]
    actual=$(RELEASE_EVENT=push REQUEST_TAG="$tag" bash "$tmp/scripts/select-release-request.sh")
    [[ "$actual" == "$expected" ]]
    actual=$(RELEASE_EVENT=workflow_dispatch BUMP="$level" FIRST_MAJOR=false bash "$tmp/scripts/select-release-request.sh")
    [[ "$actual" == "$expected" ]]
done
for tag in release-request release-request-first-major; do
    [[ "$tag" != v[0-9]*.[0-9]*.[0-9]* ]]
    actual=$(RELEASE_EVENT=push REQUEST_TAG="$tag" bash "$tmp/scripts/select-release-request.sh")
    case "$tag" in
        release-request) [[ "$actual" == v0.8.3 ]] ;;
        *) [[ "$actual" == v1.0.0 ]] ;;
    esac
done
reject env RELEASE_EVENT=workflow_dispatch FIRST_MAJOR=true BUMP=minor bash "$tmp/scripts/select-release-request.sh"
reject env RELEASE_EVENT=workflow_dispatch FIRST_MAJOR=true BUMP=major bash "$tmp/scripts/select-release-request.sh"
reject env RELEASE_EVENT=workflow_dispatch BUMP=invalid bash "$tmp/scripts/select-release-request.sh"
reject env RELEASE_EVENT=push REQUEST_TAG=v9.9.9 bash "$tmp/scripts/select-release-request.sh"
actual=$(RELEASE_EVENT=workflow_dispatch BUMP=auto bash "$tmp/scripts/select-release-request.sh")
[[ "$actual" == v0.8.3 ]]

git -C "$tmp" tag v1.2.3
assert_version v1.2.4
assert_version v1.3.0 --bump minor
assert_version v2.0.0 --bump major
reject bash "$tmp/scripts/release.sh" --print-version --first-major
cp "$tmp/api" "$tmp/$api"
commit_api 'Add configuration key after v1'
assert_version v1.3.0 --bump patch
sed '/{"DEV_IMAGE",/d' "$tmp/api" > "$tmp/$api"
commit_api 'Remove configuration key after v1'
assert_version v2.0.0 --bump minor

# Exercise the actual prompt and emitted dispatch arguments without pushing.
(
    # shellcheck source=scripts/release.sh
    source "$ROOT/scripts/release.sh"
    ROOT_DIR=$tmp
    git() {
        if [[ "${1:-}" == push ]]; then
            printf '%s\n' "$@" > "$tmp/push"
        else
            command git "$@"
        fi
    }
    command git -C "$tmp" show "$baseline:$api" > "$tmp/$api"
    commit_api 'Restore baseline API again'
    select_release_version
    REQUESTED_BUMP=minor
    select_release_version
    choose_bump <<< '' > "$tmp/prompt"
    grep -Fq 'Automatic bump: patch.' "$tmp/prompt"
    grep -Fq 'Requested minimum bump: minor.' "$tmp/prompt"
    grep -Fq 'Selected version after applying the minimum: v1.3.0.' "$tmp/prompt"
    choose_bump <<< major > "$tmp/prompt"
    [[ "$SELECTED_VERSION" == v2.0.0 ]]
    confirm_release <<< y > /dev/null
    dispatch_release > /dev/null
    pushed=$(tail -n 1 "$tmp/push")
    object=${pushed%%:*}
    [[ "$object" =~ ^[0-9a-f]{40}$ && "$pushed" == "$object:refs/tags/release-request-bump-major-$object" ]]
    REQUESTED_BUMP=""
    dispatch_release > /dev/null
    pushed=$(tail -n 1 "$tmp/push")
    object=${pushed%%:*}
    [[ "$object" =~ ^[0-9a-f]{40}$ && "$pushed" == "$object:refs/tags/release-request-$object" ]]
    YES=true
    choose_bump < /dev/null
)
# Malformed base versions must fail before selection or arithmetic, even when
# bumping would otherwise erase the malformed component.
git -C "$tmp" tag -d v0.8.2 v1.2.3 > /dev/null
for tag in v09.2.3 v9.02.3 v9.2.03; do
    git -C "$tmp" tag "$tag"
    reject bash "$tmp/scripts/release.sh" --print-version
    grep -Fq "invalid version '$tag'" "$tmp/err"
    reject bash "$tmp/scripts/release.sh" --print-version --bump major
    git -C "$tmp" tag -d "$tag" > /dev/null
done
# Failed required inspections cannot authorize a release, including with
# plausible partial output and a conditional first-major decision.
for partial in '' v0.8.2; do
    for check in ensure_clean_tree ensure_no_local_only_version_tags; do
        if (
            source "$ROOT/scripts/release.sh"
            # shellcheck disable=SC2329
            git() { printf '%s' "$partial"; return 42; }
            "$check"
        ) > "$tmp/out" 2> "$tmp/err"; then
            echo "Accepted failed $check" >&2; exit 1
        fi
        [[ ! -s "$tmp/out" && -s "$tmp/err" ]]
    done
    (
        source "$ROOT/scripts/release.sh"
        # shellcheck disable=SC2329 # Invoked through release_git.
        git() { printf '%s' "$partial"; return 42; }
        status=0
        has_v1_or_later_tag || status=$?
        [[ "$status" == 2 ]]
    )
done
for inspection in latest major selected; do
    if (
        source "$ROOT/scripts/release.sh"
        ROOT_DIR=$tmp
        git() {
            case "${1:-}" in tag|rev-parse|for-each-ref) return 42 ;; esac
            command git "$@"
        }
        case "$inspection" in
            latest) main --print-version ;;
            major) FIRST_MAJOR=true; select_version v0.0.0 initial ;;
            selected) select_version v0.0.0 initial ;;
        esac
        echo 'unexpected success'
    ) > "$tmp/out" 2> "$tmp/err"; then
        echo "Accepted failed $inspection tag read" >&2; exit 1
    fi
    [[ ! -s "$tmp/out" && -s "$tmp/err" ]]
done
echo 'Release selection and request tests passed'
