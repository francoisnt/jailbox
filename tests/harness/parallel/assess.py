"""Check the disposable assessment fixtures without starting a VM."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
SKILL = ROOT / ".agents/skills/assess"
sys.path.insert(0, str(SKILL))
import fixtures


class Assessment(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.home = Path(directory.name)

    def test_seed_preserves_an_uncommitted_edit_and_a_reproducible_failure(self):
        env = patch.dict(
            os.environ,
            {"HOME": str(self.home), "PATH": os.environ["PATH"], "GIT_CONFIG_NOSYSTEM": "1"},
            clear=True,
        )
        env.start()
        self.addCleanup(env.stop)
        fixtures.project(self.home)
        repo = self.home / "seed"
        self.assertEqual(
            subprocess.check_output(["git", "status", "--porcelain"], cwd=repo), b" M notes\n"
        )
        self.assertEqual(
            subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=repo),
            subprocess.check_output(["git", "rev-parse", "main"], cwd=self.home / "origin.git"),
        )
        shutil.copyfile(repo / "fixture.txt", repo / "dependency.py")
        for source, status in (("return n", 1), ("return inc(n)", 0)):
            calc = repo / "calc.py"
            calc.write_text(calc.read_text().replace("return n", source))
            result = subprocess.run(
                [sys.executable, "-B", "-m", "unittest"], cwd=repo, capture_output=True
            )
            self.assertEqual(result.returncode, status, result.stderr)
            if status:
                self.assertIn(b"2 != 3", result.stderr)

    def test_installer_fixture_only_serves_requested_version(self):
        asset = self.home / "SHA256SUMS"
        asset.write_text("sample")
        destination = self.home / "output"
        env = dict(
            os.environ,
            INSTALLER_TEST_TAG="v0.6.0",
            INSTALLER_ASSETS=str(self.home),
            INSTALLER_REQUESTS=str(self.home / "requests"),
        )
        for version in ("v9.8.8", "v0.6.0"):
            url = f"https://github.com/francoisnt/jailbox/releases/download/{version}/SHA256SUMS"
            result = subprocess.run(
                [
                    sys.executable,
                    ROOT / "tests/fixtures/release-installer/curl.py",
                    "-fsSL",
                    url,
                    "-o",
                    destination,
                ],
                env=env,
                capture_output=True,
            )
            if version == "v9.8.8":
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(destination.exists())
            else:
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(destination.read_bytes(), asset.read_bytes())


if __name__ == "__main__":
    unittest.main()
