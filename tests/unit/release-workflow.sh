#!/bin/bash
set -euo pipefail
ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
workflow=${1:-"$ROOT/.github/workflows/release.yml"}
canary=${2:-"$ROOT/.github/workflows/release-check.yml"}
gates=${3:-"$ROOT/.github/workflows/test-gates.yml"}
pr_checks="$ROOT/.github/workflows/pr-checks.yml"
# shellcheck source=tests/lib/gates.sh
source "$ROOT/tests/lib/gates.sh"

job() { awk -v job="  $2:" '$0 == job {found=1; next} found && /^  [[:alnum:]_-]+:/ {exit} found' "$1"; }

grep -Fxq '      - "release-request"' "$workflow"
grep -Fxq '      - "release-request-*"' "$workflow"

# Ensure the real workflow connects both inputs to the tested decoder, keeps
# all gates as publication prerequisites, and builds only before tagging.
grep -Fq 'bash scripts/select-release-request.sh' "$workflow"
# shellcheck disable=SC2016 # These are literal GitHub Actions expressions.
for binding in 'RELEASE_EVENT: ${{ github.event_name }}' \
    'REQUEST_TAG: ${{ github.ref_name }}' 'FIRST_MAJOR: ${{ inputs.first_major }}' \
    'BUMP: ${{ inputs.bump }}'; do
    grep -Fq "$binding" "$workflow"
done
# Pushes to dev and PR updates trigger gates. Merging into master adds no run.
pr_events=$(awk '/^on:/{found=1; next} found && /^[^[:space:]]/{exit} found && NF' "$pr_checks")
[[ "$pr_events" == $'  push:\n    branches: ["dev"]\n  pull_request:' ]]
pr_test_gates=$(job "$pr_checks" test-gates)
pr_result=$(job "$pr_checks" pr-gates)
grep -Fxq '    name: PR gates' <<< "$pr_result"
grep -Fxq '    needs: test-gates' <<< "$pr_result"
grep -Fxq '    if: always()' <<< "$pr_result"
# shellcheck disable=SC2016 # Match the workflow command literally.
grep -Fxq '        run: test "$GATES_RESULT" = success' <<< "$pr_result"

# Each release runs fresh gates. GitHub's default success condition requires
# all publication prerequisites to pass, including the full gates.
release_test_gates=$(job "$workflow" test-gates)
publish_job=$(job "$workflow" publish)
grep -Fxq '    needs: select-version' <<< "$release_test_gates"
grep -Fxq '    needs: [select-version, test-gates, package, install]' <<< "$publish_job"
if grep -Eq '^    if:' <<< "$release_test_gates"$'\n'"$publish_job"; then exit 1; fi
for caller in "$pr_test_gates" "$release_test_gates"; do
    grep -Fxq '    uses: ./.github/workflows/test-gates.yml' <<< "$caller"
    grep -Fxq '      run_editor: true' <<< "$caller"
    if grep -Fq 'lifecycle_jobs:' <<< "$caller"; then exit 1; fi
done
# Everyday checks skip the scarce macOS runners. Releases keep the default.
grep -Fxq '      run_macos: false' <<< "$pr_test_gates"
if grep -Fq 'run_macos:' <<< "$release_test_gates"; then exit 1; fi
[[ $(grep -A3 -Fx '      run_macos:' "$gates" | grep -Fxc '        default: true') = 2 ]]

# ShellCheck runs once in its own gate; portable environments do not repeat it.
lint_job=$(job "$gates" lint)
grep -Fxq '        run: bash tests/run lint' <<< "$lint_job"
grep -Fq 'path: testlog/shellcheck-cache/success' <<< "$lint_job"
portable_job=$(job "$gates" portable)
# shellcheck disable=SC2016 # Match the GitHub Actions expression literally.
grep -Fxq '        os: ${{ fromJSON(inputs.run_macos && '\''["ubuntu-24.04", "macos-latest"]'\'' || '\''["ubuntu-24.04"]'\'') }}' <<< "$portable_job"
if grep -Fq 'shellcheck-cache' <<< "$portable_job"; then exit 1; fi
# Relay is mandatory on Linux and needs neither editor nor server setup on the host.
relay_job=$(job "$gates" relay)
grep -Fxq '    runs-on: ubuntu-24.04' <<< "$relay_job"
grep -Fxq '    needs: go-version' <<< "$relay_job"
if grep -Eq '^    if:' <<< "$relay_job"; then exit 1; fi
[[ $(grep -cE '^        if:' <<< "$relay_job") = 1 ]]
grep -Fxq '        run: bash tests/ci/capture-step.sh relay setup-host bash tests/ci/setup-linux.sh' <<< "$relay_job"
grep -Fxq '        run: bash tests/run relay' <<< "$relay_job"
# Both shards must run; tests/e2e/relay.py rejects any other shard count.
grep -Fxq '        shard: [1, 2]' <<< "$relay_job"
# shellcheck disable=SC2016 # Literal GitHub Actions expression.
grep -Fxq '          JAILBOX_RELAY_SHARD: ${{ matrix.shard }}/2' <<< "$relay_job"
relay_upload=$(awk '/^      - name: Upload relay logs$/{found=1; next} found && /^      - /{exit} found' <<< "$relay_job")
grep -Fxq '        if: always()' <<< "$relay_upload"
grep -Fq '        uses: actions/upload-artifact@' <<< "$relay_upload"
# shellcheck disable=SC2016 # Literal GitHub Actions expression.
grep -Fxq '          name: relay-logs-${{ matrix.shard }}' <<< "$relay_upload"
grep -Fxq '            testlog/*/relay/' <<< "$relay_upload"
if grep -Fq 'matrix-scope' "$gates" "$pr_checks"; then exit 1; fi
# shellcheck disable=SC2016 # Literal GitHub Actions expression.
grep -Fq 'JAILBOX_LIFECYCLE_SHARD: ${{ matrix.shard }}/8' "$gates"
grep -Fxq '        shard: [1, 2, 3, 4, 5, 6, 7, 8]' "$gates"
# Shards cannot see each other, so a later job checks coverage across all logs.
coverage_job=$(job "$gates" matrix-coverage)
grep -Fxq '    needs: [go-version, matrix]' <<< "$coverage_job"
if grep -Fq 'if:' <<< "$coverage_job"; then exit 1; fi
grep -Fxq '          pattern: matrix-logs-*' <<< "$coverage_job"
grep -Fxq '        run: bash tests/ci/check-matrix-coverage.sh 8 matrix-logs' <<< "$coverage_job"
grep -Fxq '            dist/install.sh' "$workflow"
for platform in linux-amd64 linux-arm64 darwin-amd64 darwin-arm64; do
    grep -Fxq "            platform: $platform" "$workflow"
done
# One gate run and its release package use one exact Go release: the newest
# patch of the src/go.mod series, whatever form Go's tools give the directive.
for file in "$workflow" "$gates"; do
    if grep -Fq 'go-version-file:' "$file" || grep -Fq 'check-latest:' "$file"; then exit 1; fi
done
# shellcheck disable=SC2016 # Match the workflow expression literally.
resolved='${{ needs.go-version.outputs.version }}'
for gate in "${ALL_GATES[@]}"; do
    gate_job=$(job "$gates" "$gate")
    grep -Fxq '    needs: go-version' <<< "$gate_job"
    grep -Fxq "          go-version: $resolved" <<< "$gate_job"
done
[[ $(grep -cF "go-version: $resolved" "$gates") = "$((${#ALL_GATES[@]} + 1))" ]]
[[ $(grep -cFx '    needs: go-version' "$gates") = "${#ALL_GATES[@]}" ]]
# shellcheck disable=SC2016 # Match the workflow command literally.
grep -Fq 'version=$(bash scripts/go-version.sh "$REQUESTED")' "$gates"
grep -Fxq "          go-version: $resolved" <<< "$coverage_job"
# shellcheck disable=SC2016 # Match the workflow expression literally.
release_toolchain='${{ needs.select-version.outputs.go_version }}'
grep -Fxq "      go_version: $release_toolchain" <<< "$release_test_gates"
for consumer in package publish; do
    grep -Fxq "          go-version: $release_toolchain" <<< "$(job "$workflow" "$consumer")"
done
# shellcheck disable=SC2016 # Match the workflow command literally.
grep -Fq 'version=$(bash scripts/go-version.sh)' "$workflow"
go_series=$(bash "$ROOT/scripts/go-series.sh")
grep -Fq "golang:$go_series-trixie " "$ROOT/Containerfile"
# The release checks its pins before running gates or building its package.
release_go=$(job "$workflow" select-version)
# shellcheck disable=SC2016 # Match the workflow expressions literally.
grep -Fxq '      go_version: ${{ steps.resolve.outputs.version }}' <<< "$release_go"
# shellcheck disable=SC2016
grep -Fxq '          go-version: ${{ steps.resolve.outputs.version }}' <<< "$release_go"
for consumer in "$release_go" "$publish_job" "$coverage_job"; do
    awk '/uses: actions\/setup-go@/ {setup=1}
         /run: bash scripts\/select-release-request.sh|python3 scripts\/lib\/release_notes.py render|run: bash tests\/ci\/check-matrix-coverage.sh/ {if (!setup) exit 1; found=1}
         END {if (!found) exit 1}' <<< "$consumer"
done
grep -Fxq '        run: bash scripts/plan-updates.sh --check' <<< "$release_go"
grep -Fxq '    needs: select-version' <<< "$(job "$workflow" package)"
if grep -Eq 'apply-updates|update-candidate|report-updates|canary[.]yml|release-check[.]yml|compatibility/master[.]csv' "$workflow" "$gates"; then
    exit 1
fi
if grep -Eq 'apply-updates|plan-updates|resolve-updates|update-candidate|workflow_call|test-gates[.]yml|git push' "$canary"; then
    exit 1
fi
# shellcheck disable=SC2016 # Match the workflow command literally.
grep -Fxq '        run: bash scripts/plan-release-check.sh >> "$GITHUB_OUTPUT"' "$canary"
grep -Fq 'bash tests/ci/editor-gate.sh setup' "$canary"
grep -Fxq '        run: bash scripts/report-release-check.sh' "$canary"
# Each editor has its own job and passes its result as that job's output, so
# a rerun job that stops early leaves no result rather than an old one. Both
# jobs share one list of steps.
for editor in code codium; do
    editor_job=$(job "$canary" "release-check-$editor")
    grep -Fxq "      EDITOR_CLI: $editor" <<< "$editor_job"
    # shellcheck disable=SC2016 # Literal GitHub Actions expression.
    grep -Fxq '      outcome: ${{ steps.outcome.outputs.outcome }}' <<< "$editor_job"
    upper=${editor^^}
    grep -Fxq "          ${upper}_OUTCOME: \${{ needs.release-check-$editor.outputs.outcome }}" "$canary"
done
grep -Fxq '    steps: &release-check-steps' <<< "$(job "$canary" release-check-code)"
grep -Fxq '    steps: *release-check-steps' <<< "$(job "$canary" release-check-codium)"
grep -Fxq '    needs: [resolve, release-check-code, release-check-codium]' <<< "$(job "$canary" report)"
grep -Fq "printf 'outcome=%s\n' \"\$outcome\" | tee -a \"\$GITHUB_OUTPUT\"" "$canary"
if grep -Eq 'download-artifact|editor-check-outcome|check_id|matrix' "$canary"; then exit 1; fi
[[ $(grep -c 'contents: write' "$canary") == 1 ]]
if grep -Fq 'contents: write' "$gates"; then exit 1; fi
awk -f "$ROOT/tests/lib/release-order.awk" "$workflow"
# shellcheck disable=SC2016 # Match the validator invocation literally.
grep -Fq 'bash "$ROOT_DIR/scripts/validate-release.sh" "$version" "$stage"' "$ROOT/scripts/build-tarball.sh"
grep -Fxq '        run: bash scripts/select-release-request.sh --cleanup' "$workflow"
# Scope assertions to the recorder jobs: unrelated success guards do not count.
release_record=$(job "$workflow" record-compatibility)
grep -Fxq '    needs: [select-version, publish]' <<< "$release_record"
# shellcheck disable=SC2016 # Match the output expressions literally.
for mapping in 'bash_version RUNTIME_BASH_VERSION runtime_bash_version' \
    'podman_version RUNTIME_PODMAN_VERSION runtime_podman_version' \
    'tested_at TESTED_AT tested_at' 'run_url TEST_RUN_URL test_run_url'; do
    read -r publish_output variable gate_output <<< "$mapping"
    grep -Fxq "      $publish_output: \${{ needs.test-gates.outputs.$gate_output }}" <<< "$publish_job"
    grep -Fxq "          $variable: \${{ needs.test-gates.outputs.$gate_output }}" <<< "$publish_job"
    grep -Fxq "          $variable: \${{ needs.publish.outputs.$publish_output }}" <<< "$release_record"
done
# shellcheck disable=SC2016 # Checkout must survive deletion of the request tag.
grep -Fxq '          ref: ${{ needs.select-version.outputs.commit }}' <<< "$release_record"
# shellcheck disable=SC2016 # Preserve the tested commit in release history.
grep -Fxq '          TESTED_COMMIT: ${{ needs.select-version.outputs.commit }}' <<< "$release_record"
grep -Fxq '    if: always() && needs.select-version.result == '\''success'\'' && needs.publish.result == '\''success'\''' <<< "$release_record"
echo 'Release workflow contract passed'
