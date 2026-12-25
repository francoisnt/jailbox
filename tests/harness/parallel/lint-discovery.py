import os
from pathlib import Path
import re
import subprocess
import sys
import time
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from lint_fixture import Lint, BASH, BROKEN


class Discovery(Lint):
    def setUp(self):
        super().setUp()
        self.copy(
            "scripts/build-tarball.py",
            "scripts/release-platforms.txt",
            "tests/run",
            *(
                "scripts/lib/" + file
                for file in (
                    "release_assets.py",
                    "release_bundle.py",
                    "compatibility_history.py",
                    "dependency_updates.py",
                )
            ),
            "tests/portable/syntax.py",
        )
        self.scripts = [
            "tests/harness/parallel/future.sh",
            "tests/harness/exclusive/future.sh",
            "src/host/core/future.sh",
            "src/host/frontend/future.sh",
            "src/container/fixtures/future.sh",
            "src/container/fixtures/extensionless",
            "tests/extensionless",
            "tests/future.sh",
        ]
        for name in [*self.scripts, "src/jailbox", "src/install.sh"]:
            self.put(name, BASH)
        self.put("src/container/fixtures/portable.sh", "#!/bin/sh\ntrue\n")

    def test_routing(self):
        self.lint(record=True)
        calls = self.calls.read_text()
        self.assertNotIn("tests/run", calls)
        for script in self.scripts:
            self.assertRegex(calls, rf"(?m)--shell=bash .*{re.escape(script)}($| )")
        self.assertRegex(calls, r"(?m)--shell=sh .*src/container/fixtures/portable\.sh($| )")
        self.assertRegex(
            calls, r"(?m)--check-sourced --external-sources --shell=bash .*src/jailbox($| )"
        )

    def test_diagnostics(self):
        self.assertIn("ShellCheck passed", self.lint())
        self.put("src/jailbox", BROKEN)
        self.put("tests/later.sh", BROKEN)
        output = self.lint("--format", "gcc", success=False)
        for name in ("src/jailbox", "tests/later.sh"):
            self.assertRegex(output, rf"(?m)^{re.escape(name)}:.*SC2086")

    def test_invalid_source_stops_before_analysis(self):
        self.put("src/container/fixtures/missing-shell.sh", "true\n")
        self.assertIn("unsupported shell shebang", self.lint(record=True, success=False))
        self.assertFalse(self.calls.exists())

    def test_cancellation(self):
        marker = self.root / "pid"
        with subprocess.Popen(
            [sys.executable, "scripts/lint.py"],
            env=dict(self.env, PATH=self.path, LINT_PID=str(marker)),
            cwd=self.project,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        ) as process:
            try:
                deadline = time.monotonic() + 10
                while not marker.exists() or not marker.read_text():
                    self.assertIsNone(process.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                process.terminate()
                output, _ = process.communicate(timeout=10)
                self.assertEqual(process.returncode, 143, output)
                self.assertEqual(len(self.calls.read_text().splitlines()), 1)
                with self.assertRaises(ProcessLookupError):
                    os.kill(int(marker.read_text()), 0)
            finally:
                if process.poll() is None:
                    process.kill()

    def test_runtime_syntax(self):
        def syntax(status):
            result = self.command(sys.executable, "tests/portable/syntax.py", status=status)
            return result.stdout + result.stderr

        def packaging():
            result = self.command(
                sys.executable,
                "scripts/build-tarball.py",
                "v9.9.9",
                status=None,
            )
            self.assertFalse((self.project / "dist").exists())
            return result.stdout + result.stderr

        file = "src/container/runtime/bin/future"
        for contents in ("", "true", "#!/usr/bin/unsupported"):
            self.put(file, contents)
            self.assertIn("unsupported shell shebang", self.lint(success=False))
            for output in (syntax(None), packaging()):
                self.assertIn(b"unsupported shell shebang", output)
        for shell in ("bash", "sh"):
            path = self.put(file, "#!/bin/" + shell)
            syntax(0)
            self.calls.unlink(missing_ok=True)
            self.lint(record=True)
            self.assertRegex(self.calls.read_text(), rf"(?m)--shell={shell} .*{file}($| )")
            path.write_text(f"#!/bin/{shell}\nif\n")
            syntax(None)
            result = packaging()
            self.assertIn(b"container/runtime/bin/future", result)
            self.assertIn(b"invalid container shell source", result)


if __name__ == "__main__":
    unittest.main()
