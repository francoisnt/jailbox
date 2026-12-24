from pathlib import Path
import sys
import unittest
import re
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from lint_fixture import Lint, BASH, BROKEN


class Discovery(Lint):
    def setUp(self):
        super().setUp()
        self.copy(
            "scripts/build-tarball.py",
            "tests/run",
            *(
                "scripts/lib/" + file
                for file in (
                    "container-shells.sh",
                    "shell_syntax.py",
                    "release_assets.py",
                    "release_bundle.py",
                    "compatibility_history.py",
                    "dependency_updates.py",
                    "process-pool.sh",
                    "worker-resources.sh",
                    "lint-cache-key.py",
                )
            ),
            *("tests/lib/" + file for file in ("logging.sh", "run-suite.py", "runner_log.py")),
        )
        self.scripts = [
            "tests/harness/parallel/future.sh",
            "tests/harness/exclusive/future.sh",
            "src/host/core/future.sh",
            "src/host/frontend/future.sh",
            "src/container/fixtures/future.sh",
            "src/container/fixtures/extensionless",
            *(f"tests/future-{i}.sh" for i in range(1, 10)),
        ]
        for name in [*self.scripts, "src/jailbox", "src/install.sh"]:
            self.put(name, BASH)
        self.put("src/container/fixtures/portable.sh", "#!/bin/sh\ntrue\n")

    def key(self, **env):
        return (
            self.command(sys.executable, "scripts/lib/lint-cache-key.py", env=env)
            .stdout.decode()
            .strip()
        )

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

    def test_cache(self):
        output = self.lint()
        self.assertIn("ShellCheck passed", output)
        self.assertLessEqual(output.count("Progress: ShellCheck:"), 1)
        self.assertNotRegex(output, "shellcheck: starting|shellcheck: .*: passed")
        (folder,) = (self.project / "testlog").glob("*/lint/shellcheck")
        self.assertIn("host modules: passed", (folder / "timings.log").read_text())
        self.assertIn("cached identical inputs", self.lint())
        baseline = self.key()
        output = self.root / "github-output"
        self.command(
            sys.executable,
            "scripts/lib/lint-cache-key.py",
            "--github-output",
            env={"GITHUB_OUTPUT": str(output)},
        )
        self.assertEqual(output.read_text(), f"key={baseline}\n")
        self.put("README.md", "documentation only")
        self.assertEqual(self.key(), baseline)
        path = self.put("tests/cache-source.sh", BASH)
        added = self.key()
        self.assertTrue(added and added != baseline)
        path = path.rename(path.with_name("renamed-source.sh"))
        renamed = self.key()
        self.assertTrue(renamed and renamed != added)
        self.cache.write_text(renamed + "\n")
        path.write_text(BROKEN)
        self.assertIn("SC2086", self.lint(success=False))
        self.assertFalse(self.cache.exists())
        path.unlink()
        self.assertEqual(self.key(), baseline)
        self.cache.write_text(baseline + "\n")
        self.assertNotIn("cached identical inputs", self.lint("--format", "gcc"))
        self.assertFalse(self.cache.exists())
        rc = self.put(".shellcheckrc", "disable=SC2086\n")
        self.assertFalse(self.key())
        rc.unlink()
        self.assertFalse(self.key(SHELLCHECK_OPTS="--exclude=SC2086"))
        self.assertFalse(self.key(SHELLCHECK_LIB="/tmp"))
        self.stub.write_text(f'#!/bin/bash\nexec "{shutil.which("shellcheck")}" "$@"\n')
        key = self.key(PATH=self.path)
        self.assertTrue(key and key != baseline)
        self.cache.write_text(baseline + "\n")
        self.put("src/container/fixtures/missing-shell.sh", "true\n")
        self.assertIn("unsupported shell shebang", self.lint(success=False))
        self.assertFalse(self.cache.exists())

    def test_runtime_syntax(self):
        def syntax(status):
            result = self.command(
                "bash",
                "-c",
                r"""source scripts/lib/container-shells.sh
check_container_syntax "$PWD/src" || exit 1
printf 'bash %s\n' "${container_bash[@]}"
printf 'sh %s\n' "${container_sh[@]}"
""",
                status=status,
            )
            return result.stdout + result.stderr

        def packaging():
            result = self.command(sys.executable, "scripts/build-tarball.py", "v9.9.9", status=None)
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
            self.assertIn(f"{shell} {path}".encode(), syntax(0).splitlines())
            path.write_text(f"#!/bin/{shell}\nif\n")
            syntax(None)
            result = packaging()
            self.assertIn(b"container/runtime/bin/future", result)
            self.assertIn(b"invalid container shell source", result)


if __name__ == "__main__":
    unittest.main()
