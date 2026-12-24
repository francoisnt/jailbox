"""Exercise the real dispatcher with isolated tools and cheap suites."""

from pathlib import Path
import os
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]
LOCAL = "scripts/build-programs|--local"
GO = [
    "go|test -mod=readonly -count=1 ./...",
    "go|test -mod=readonly -tags jailbox_matrix -count=1 ./host/core/internal/fault",
]
WINDOWS = "go|build -mod=readonly ./internal/... ./host/frontend/..."
RUFF = ["ruff|check --no-cache .", "ruff|format --no-cache --check ."]
SHARED = [
    "scripts/gen-tested-matrix|--check",
    "scripts/lib/public_api|--check",
    "scripts/build-programs|--matrix-core",
    "scripts/build-programs|--wrapper-tests",
]
RUNTIME = [
    LOCAL,
    "tests/integration/build-checkout|",
    "tests/integration/wrapper-images|",
    "tests/e2e/headless|",
    "tests/lib/image_sessions|",
]
MATRIX = [
    LOCAL,
    "tests/integration/wrapper-images|--prepare-only debian",
    "tests/integration/lifecycle-state|",
]
RELAY = [LOCAL, "tests/e2e/relay|--prepare-only", "tests/e2e/relay|"]
DEV = [
    "scripts/build-programs|--check-platforms",
    "scripts/check-go|",
    *GO,
    "go|darwin|vet -mod=readonly ./...",
    WINDOWS,
    "tests/portable/syntax|",
    "scripts/lint|--worktree",
    *RUFF,
    *SHARED,
]


class Dispatch(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.tree = Path(temp.name).resolve()
        self.tools = self.tree / "bin"
        self.trace = self.tree / "suites"
        self.output = self.tree / "output"
        self.summary = self.tree / "summary"
        self.env = dict(
            os.environ,
            JAILBOX_TEST_JOB_LIMIT="1",
            GITHUB_ACTIONS="false",
            DISPLAY=":fixture",
            JAILBOX_EDITOR="code",
            PATH=f"{self.tools}:{os.environ['PATH']}",
            FIXTURE_TREE=str(self.tree),
            SUITE_TRACE=str(self.trace),
            GITHUB_OUTPUT=str(self.output),
            GITHUB_STEP_SUMMARY=str(self.summary),
            JAILBOX_TEST_LOG_ACTIVE="false",
            JAILBOX_TEST_LOG_SCRIPT="",
        )
        for path in (
            "src",
            "bin",
            "tests/lib",
            "scripts/lib",
            "tests/unit",
            "tests/harness/parallel",
            "tests/harness/exclusive",
        ):
            (self.tree / path).mkdir(parents=True)
        for name in (
            "tests/run",
            "scripts/lib/worker-resources.sh",
            *(
                "tests/lib/" + name
                for name in "gates.py gates.txt portable.py workers.py runner_log.py run-suite.py".split()
            ),
        ):
            shutil.copy(ROOT / name, self.tree / name)
        (self.tools / "python3").symlink_to(sys.executable)
        for name in "podman ssh ssh-agent ssh-add ssh-keygen openssl shellcheck code".split():
            (self.tools / name).symlink_to("/usr/bin/true")
        fixture = (ROOT / "tests/fixtures/gate-tool.py").read_bytes()
        for name in (
            "bin/go",
            "bin/git",
            "bin/ruff",
            "bin/uname",
            "scripts/lib/public_api.py",
            "tests/integration/lifecycle-state.py",
            "tests/integration/build-checkout.py",
            "tests/lib/image_sessions.py",
            "tests/e2e/relay.py",
            "tests/portable/smoke.py",
            "tests/portable/syntax.py",
            "scripts/build-programs.sh",
            "scripts/lint.sh",
            "scripts/check-go.sh",
            "scripts/gen-tested-matrix.sh",
            "tests/e2e/editor-smoke.py",
            "tests/ci/check-minimum-git.sh",
            "tests/integration/wrapper-images.py",
            "tests/e2e/headless.py",
        ):
            path = self.tree / name
            path.parent.mkdir(exist_ok=True)
            if path.suffix == ".sh":
                path.write_text('exec python3 "$0.py" "$@"\n')
                path = path.with_suffix(".sh.py")
            path.write_bytes(b"#!" + os.fsencode(sys.executable) + b" -ISB\n" + fixture)
            path.chmod(0o755)

    def invoke(self, *args, fail=False, expected=None, **env):
        self.trace.write_text("")
        self.output.write_text("")
        result = subprocess.run(
            [self.tree / "tests/run", *args],
            env=self.env | env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        self.assertEqual(bool(result.returncode), fail, result.stdout)
        self.calls = self.trace.read_text().splitlines()
        if expected is not None:
            self.assertEqual(self.calls, expected, result.stdout)
        return result.stdout

    def test_order(self):
        for flag in ("-h", "--help"):
            text = self.invoke(flag, expected=[])
            self.assertIn("Usage: run [dev [SUITE ...]|GATE ...]", text.splitlines())
            self.assertRegex(text, r"(?m)^  relay +Prepare test images")
            self.assertNotRegex(text, r"(?m)^\[")
        self.invoke("runtime", expected=RUNTIME)
        self.invoke("matrix", expected=MATRIX)
        self.invoke("relay", expected=RELAY)
        text = self.invoke(
            "relay",
            "runtime",
            fail=True,
            FIXTURE_FAILED_SUITE="tests/e2e/relay",
            expected=RELAY[:2],
        )
        self.assertNotIn("jailbox test gate: runtime", text)
        self.assertRegex(
            self.invoke("runtime-full", fail=True, expected=[]),
            "unknown test gate: runtime-full .*relay",
        )
        self.invoke("runtime", fail=True, FIXTURE_BUILD_STATUS="42", expected=[LOCAL])
        self.invoke(
            expected=[
                "scripts/check-go|",
                "scripts/lint|",
                *RUFF,
                LOCAL,
                *GO,
                WINDOWS,
                *SHARED,
                "tests/portable/smoke|",
                *RUNTIME,
                *MATRIX,
                LOCAL,
                "tests/integration/wrapper-images|--prepare-only debian fedora",
                "tests/e2e/editor-smoke|",
                *RELAY,
            ]
        )

    def test_ci(self):
        self.env.update(GITHUB_ACTIONS="true")
        self.invoke("portable", fail=True, FIXTURE_BUILD_STATUS="42", expected=[LOCAL])
        (log,) = self.tree.glob("testlog/*/portable/gate.log")
        self.assertRegex(log.read_text(), "FAIL +portable/build-programs")
        text = self.invoke("runtime", expected=RUNTIME)
        self.assertRegex(self.summary.read_text(), r"(?m)^\| runtime \| 5 \| 0 \| [0-9]+s \|$")
        self.assertRegex(text, r"(?m)^\[[0-9:]+\] jailbox tests .* UTC$")
        self.invoke("editor", fail=True, FIXTURE_BUILD_STATUS="42")
        self.assertFalse(self.output.read_text())
        for suite in ("tests/integration/wrapper-images", "tests/e2e/editor-smoke"):
            self.invoke("editor", fail=True, FIXTURE_FAILED_SUITE=suite)
            self.assertIn("test_failed=true", self.output.read_text().splitlines())
        major = int(subprocess.check_output(["bash", "-c", 'echo "${BASH_VERSINFO[0]}"']))
        for host in ("Linux", "Darwin"):
            self.invoke("portable", FIXTURE_HOST_OS=host)
            self.assertEqual(
                "tests/ci/check-minimum-git|" in self.calls, host == "Linux" and major >= 5
            )

    def test_prerequisites(self):
        for gate, names in [
            ("matrix", ["ssh"]),
            ("relay", "podman git ssh ssh-agent ssh-add ssh-keygen openssl".split()),
        ]:
            for name in names:
                path = self.tools / name
                missing = self.tree / "missing"
                path.rename(missing)
                try:
                    args = [] if gate == "matrix" else ["lint", "relay"]
                    text = self.invoke(*args, PATH=str(self.tools), fail=True, expected=[])
                    self.assertIn(f"{name} is required for the {gate} gate", text)
                finally:
                    missing.rename(path)
        for env, error in [
            ({"FIXTURE_HOST_OS": "Darwin"}, "Linux is required for the relay gate"),
            ({"FIXTURE_GIT_VERSION": "git version 2.33.9"}, "host Git 2.34 or newer is required"),
            ({"FIXTURE_GIT_STATUS": "42"}, "could not determine host Git version"),
        ]:
            self.assertIn(error, self.invoke("lint", "relay", fail=True, expected=[], **env))

    def test_dev(self):
        tests = self.tree / "tests"
        (tests / "lib/dev-exclude.txt").write_text("slow.sh\nharness-slow.py\n")
        for name in (
            "unit/fast.sh",
            "unit/slow.sh",
            "unit/new.sh",
            "harness/parallel/harness-fast.sh",
            "harness/exclusive/harness-slow.py",
        ):
            path = tests / name
            if path.suffix == ".py":
                path.write_text(
                    'import os\nwith open(os.environ["SUITE_TRACE"],"a") as f: print("harness-slow",file=f)\n'
                )
            else:
                path.write_text(f'echo {path.stem} >> "$SUITE_TRACE"\n')
        text = self.invoke("dev", expected=[*DEV, "fast", "new", "harness-fast"])
        self.assertIn("Development checks passed — partial coverage", text)
        self.assertEqual(len(re.findall("PASS +dev/", text)), 12)
        text = self.invoke(
            "dev",
            "slow",
            "slow.sh",
            "fast",
            "harness-slow",
            "harness-slow.py",
            "harness-slow.sh",
            expected=[*DEV, "fast", "new", "slow", "harness-fast", "harness-slow"],
        )
        self.assertEqual(len(re.findall("PASS +dev/", text)), 14)
        self.assertRegex(
            self.invoke(
                "dev",
                fail=True,
                FIXTURE_HOST_OS="Darwin",
                FIXTURE_CROSS_VET_STATUS="42",
                expected=[*DEV[:4], "go|linux|vet -mod=readonly ./..."],
            ),
            "FAIL +dev/go-cross-vet",
        )
        self.assertRegex(
            self.invoke("dev", fail=True, FIXTURE_WINDOWS_BUILD_STATUS="42", expected=DEV[:6]),
            "FAIL +dev/windows-shared-build",
        )
        self.invoke("dev", "missing", fail=True, expected=[])
        (tests / "unit/slow.sh").write_text("exit 42\n")
        self.assertNotIn("Development checks passed", self.invoke("dev", "slow", fail=True))
        self.assertRegex(self.invoke("portable", fail=True), "FAIL +portable/unit/slow")
        (tests / "unit/slow.sh").write_text("exit 0\n")
        (tests / "harness/exclusive/harness-slow.py").write_text("raise SystemExit(42)\n")
        self.assertRegex(
            self.invoke("portable", fail=True), "FAIL +portable/harness/exclusive/harness-slow"
        )
        self.assertNotIn("tests/portable/smoke|", self.calls)


if __name__ == "__main__":
    unittest.main()
