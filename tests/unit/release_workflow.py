"""Verify the independent release, daily check and reusable gate contracts."""

from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
WORKFLOWS = ROOT / ".github/workflows"
sys.path.insert(0, str(ROOT / "tests/lib"))
from gates import GATES

sys.path.insert(0, str(ROOT / "scripts/lib"))
from release_assets import PLATFORMS


def job(document, name):
    match = re.search(rf"(?ms)^  {re.escape(name)}:\n(.*?)(?=^  [\w-]+:|\Z)", document)
    assert match, f"missing job {name}"
    return match[1]


def lines(document, *expected):
    missing = set(expected) - set(document.splitlines())
    assert not missing, missing


def output(name, key):
    return "${{ needs." + name + ".outputs." + key + " }}"


def publication(release, pr, gates):
    lines(
        release,
        '      - "release-request"',
        '      - "release-request-*"',
        "            dist/install.sh",
        "        run: python3 scripts/select_release_request.py --cleanup",
    )
    for variable, value in [
        ("RELEASE_EVENT", "github.event_name"),
        ("REQUEST_TAG", "github.ref_name"),
        ("FIRST_MAJOR", "inputs.first_major"),
        ("BUMP", "inputs.bump"),
    ]:
        assert variable + ": ${{ " + value + " }}" in release
    events = pr.split("\non:\n", 1)[1]
    events = re.split(r"(?m)^\S", events, 1)[0]
    assert [v for v in events.splitlines() if v.strip()] == [
        "  push:",
        '    branches: ["dev"]',
        "  pull_request:",
    ]
    lines(
        job(pr, "pr-gates"),
        "    name: PR gates",
        "    needs: test-gates",
        "    if: always()",
        '        run: test "$GATES_RESULT" = success',
    )
    assert "mac-install" not in job(release, "install")
    test = job(release, "test-gates")
    publish = job(release, "publish")
    lines(test, "    needs: select-version")
    lines(publish, "    needs: [select-version, test-gates, package, install]")
    assert not re.search(r"(?m)^    if:", test + "\n" + publish)
    for caller in (test, job(pr, "test-gates")):
        lines(caller, "    uses: ./.github/workflows/test-gates.yml", "      run_editor: true")
        assert "lifecycle_jobs:" not in caller
    lines(job(pr, "test-gates"), "      run_macos: false")
    assert "run_macos:" not in test
    assert "macos_only:" not in release + pr
    settings = gates.splitlines()
    assert (
        sum(
            "        default: true" in settings[i + 1 : i + 4]
            for i, v in enumerate(settings)
            if v == "      run_macos:"
        )
        == 2
    )
    platforms = re.findall(r"(?m)^ +platform: (.+)$", job(release, "install"))
    assert sorted(platforms) == sorted(PLATFORMS), (
        f".github/workflows/release.yml install matrix differs from scripts/release-platforms.txt: {platforms}"
    )
    installer = (ROOT / "install.sh").read_text()
    systems = set(re.findall(r"\) system=([a-z0-9]+) ", installer))
    machines = set(re.findall(r"\) machine=([a-z0-9]+) ", installer))
    assert sorted(f"{system}-{machine}" for system in systems for machine in machines) == sorted(
        PLATFORMS
    ), "install.sh release platforms differ from scripts/release-platforms.txt"
    assert not re.search(
        r'git tag|git push origin "\$VERSION"|uses: softprops/action-gh-release', release
    )
    ordered = (
        "python3 scripts/build_tarball.py",
        "scripts/lib/release_notes.py render --verified",
        "scripts/lib/publish_release.py",
    )
    assert all(release.count(step) == 1 for step in ordered)
    positions = [release.index(step) for step in ordered]
    assert positions == sorted(positions)
    record = job(release, "record-compatibility")
    lines(
        record,
        "    needs: [select-version, publish]",
        "          ref: " + output("select-version", "commit"),
        "          TESTED_COMMIT: " + output("select-version", "commit"),
        "    if: always() && needs.select-version.result == 'success' && needs.publish.result == 'success'",
    )
    for field, variable in [
        ("podman_version", "RUNTIME_PODMAN_VERSION"),
        ("tested_at", "TESTED_AT"),
        ("run_url", "TEST_RUN_URL"),
    ]:
        value = output("test-gates", variable.lower())
        lines(publish, f"      {field}: {value}", f"          {variable}: {value}")
        lines(record, f"          {variable}: " + output("publish", field))


def macos_checks(workflow, gates):
    lines(
        workflow,
        '    branches: ["dev", "macos/**"]',
        "  cancel-in-progress: ${{ github.ref != 'refs/heads/dev' }}",
        "  contents: read",
        "      macos_only: true",
    )
    lines(workflow, "    uses: ./.github/workflows/test-gates.yml")
    assert "secrets" not in workflow and "write" not in workflow
    for name in ("lint", "runtime", "relay", "matrix"):
        lines(job(gates, name), "    if: ${{ !inputs.macos_only }}")
    lines(job(gates, "editor"), "    if: inputs.run_editor && !inputs.macos_only")
    lines(job(gates, "portable"), "          JAILBOX_TEST_KEEP_GOING: ${{ inputs.macos_only }}")
    settings = gates.splitlines()
    defaults = [settings[i + 1 : i + 4] for i, v in enumerate(settings) if v == "      macos_only:"]
    assert len(defaults) == 2 and all("        default: false" in v for v in defaults)


def gate_jobs(gates, pr):
    for name in GATES:
        step = "python3 tests/ci/editor_gate.py test" if name == "editor" else f"tests/run {name}"
        assert step in job(gates, name)
    lines(
        job(gates, "editor"),
        "        run: python3 tests/ci/editor_gate.py setup",
        "          - code",
        "          - codium",
    )
    lint = job(gates, "lint")
    lines(lint, "        run: tests/run lint")
    portable = job(gates, "portable")
    lines(
        portable,
        """        os: ${{ fromJSON(inputs.macos_only && '["macos-latest"]' || inputs.run_macos && '["ubuntu-24.04", "macos-latest"]' || '["ubuntu-24.04"]') }}""",
    )
    relay = job(gates, "relay")
    lines(
        relay,
        "    runs-on: ubuntu-24.04",
        "    needs: go-version",
        "        run: python3 tests/ci/ci_step.py relay setup-host python3 tests/ci/setup.py linux",
        "        run: tests/run relay",
        "        shard: [1, 2]",
        "          JAILBOX_RELAY_SHARD: ${{ matrix.shard }}/2",
    )
    # Only macOS-only runs may skip it. Release and PR callers never set that input.
    assert re.findall(r"(?m)^    if:.*", relay) == ["    if: ${{ !inputs.macos_only }}"]
    assert len(re.findall(r"(?m)^        if:", relay)) == 1
    upload = relay.split("      - name: Upload relay logs\n")[1].split("\n      - ")[0]
    lines(
        upload,
        "        if: always()",
        "          name: relay-logs-${{ matrix.shard }}",
        "            testlog/*/relay/",
    )
    assert "        uses: actions/upload-artifact@" in upload
    assert "matrix-scope" not in gates + pr
    assert "JAILBOX_LIFECYCLE_SHARD: ${{ matrix.shard }}/8" in gates
    lines(gates, "        shard: [1, 2, 3, 4, 5, 6, 7, 8]")
    coverage = job(gates, "matrix-coverage")
    lines(
        coverage,
        "    needs: [go-version, matrix]",
        "          pattern: matrix-logs-*",
        "        run: python3 tests/ci/check_matrix_coverage.py 8 matrix-logs",
    )
    assert "if:" not in coverage
    assert "contents: write" not in gates


def toolchains(release, gates):
    assert not re.search("go-version-file:|check-latest:", release + gates)
    resolved = "go-version: " + output("go-version", "version")
    for name in GATES:
        lines(job(gates, name), "    needs: go-version", "          " + resolved)
    assert gates.count(resolved) == len(GATES) + 1
    assert gates.splitlines().count("    needs: go-version") == len(GATES)
    resolve = "        run: python3 scripts/go_version.py --github-output"
    lines(job(gates, "go-version"), "          REQUESTED: ${{ inputs.go_version }}", resolve)
    coverage = job(gates, "matrix-coverage")
    lines(coverage, "          " + resolved)
    selected = output("select-version", "go_version")
    lines(job(release, "test-gates"), "      go_version: " + selected)
    for name in ("package", "publish"):
        lines(job(release, name), "          go-version: " + selected)
    lines(job(release, "select-version"), resolve)
    series = subprocess.check_output(["bash", ROOT / "scripts/go-series.sh"], text=True).strip()
    assert f"golang:{series}-trixie " in (ROOT / "Containerfile").read_text()
    select = job(release, "select-version")
    assert re.search(
        r"(?m)^      assessed_go_version:\n(?:        .*\n)*?        required: true$", release
    )
    assert "REQUESTED:" not in select
    lines(
        select,
        "          ASSESSED_GO_VERSION: ${{ inputs.assessed_go_version }}",
        "          RESOLVED_GO_VERSION: ${{ steps.resolve.outputs.version }}",
        "      go_version: ${{ steps.resolve.outputs.version }}",
        "          go-version: ${{ steps.resolve.outputs.version }}",
        "        run: python3 scripts/plan_updates.py --check",
    )
    assert (
        select.index("--check-branch")
        < select.index("plan_updates.py --check")
        < select.index(resolve)
    )
    lines(
        job(release, "install"),
        '        run: python3 tests/portable/release_install.py dist "$VERSION" "$PLATFORM"',
    )
    for consumer, step in [
        (select, "run: python3 scripts/select_release_request.py\n"),
        (job(release, "publish"), "python3 scripts/lib/release_notes.py render"),
        (coverage, "run: python3 tests/ci/check_matrix_coverage.py"),
    ]:
        assert consumer.index("uses: actions/setup-go@") < consumer.index(step)
    lines(job(release, "package"), "    needs: select-version")
    assert not re.search(
        r"apply[-_]updates|update-candidate|report-updates|canary\.yml|release-check\.yml|compatibility/master\.csv",
        release + gates,
    )


def daily(check):
    assert not re.search(
        r"apply[-_]updates|plan[-_]updates|resolve-updates|update-candidate|workflow_call|test-gates\.yml|git push|download-artifact|editor-check-outcome|check_id|matrix",
        check,
    )
    lines(
        check,
        '        run: python3 scripts/plan_release_check.py >> "$GITHUB_OUTPUT"',
        "        run: python3 scripts/report_release_check.py",
    )
    assert "python3 tests/ci/editor_gate.py setup" in check
    for editor, anchor in [("code", "&"), ("codium", "*")]:
        name = "release-check-" + editor
        lines(
            job(check, name),
            "      EDITOR_CLI: " + editor,
            "      outcome: ${{ steps.outcome.outputs.outcome }}",
            "    steps: " + anchor + "release-check-steps",
        )
        lines(check, "          " + editor.upper() + "_OUTCOME: " + output(name, "outcome"))
    lines(job(check, "report"), "    needs: [resolve, release-check-code, release-check-codium]")
    steps = job(check, "release-check-code")
    lines(
        steps,
        "          ref: refs/tags/" + output("resolve", "release_tag"),
        "          persist-credentials: false",
        "        if: needs.resolve.outputs.release_editors_complete == 'true'",
        '        run: python3 tests/ci/editor_gate.py setup "$EDITORS"',
        "        if: steps.setup.outcome == 'success'",
        "        if: steps.tests.outcome == 'failure' && steps.tests.outputs.test_failed == 'true'",
        "          OUTCOME: ${{ steps.tests.outcome == 'success' && 'pass' || steps.retest.outcome == 'failure' && steps.retest.outputs.test_failed == 'true' && 'test-fail' || 'error' }}",
        '        run: echo "outcome=$OUTCOME" >> "$GITHUB_OUTPUT"',
    )
    assert steps.count("run: python3 tests/ci/editor_gate.py test") == 2
    assert steps.count("continue-on-error: true") == 2
    assert check.count("contents: write") == 1


paths = [WORKFLOWS / (name + ".yml") for name in ("release", "release-check", "test-gates")]
paths[: len(sys.argv) - 1] = map(Path, sys.argv[1:])
release, check, gates = (p.read_text() for p in paths)
pr = (WORKFLOWS / "pr-checks.yml").read_text()
publication(release, pr, gates)
gate_jobs(gates, pr)
macos_checks((WORKFLOWS / "macos-checks.yml").read_text(), gates)
toolchains(release, gates)
daily(check)
print("Release workflow contract passed")
