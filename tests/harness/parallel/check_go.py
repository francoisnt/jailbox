"""Formatting failures must stop native vet and identify the file from the checkout."""

from pathlib import Path
import runpy
import subprocess
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from runner_log import ROOT

check = runpy.run_path(str(ROOT / "scripts/check_go.py"))["check"]


class Go(unittest.TestCase):
    def test_formatting(self):
        with (
            patch("subprocess.check_output", return_value="cmd/jailcore/main.go\n"),
            patch("subprocess.run") as vet,
        ):
            with self.assertRaisesRegex(ValueError, "cmd/jailcore/main.go"):
                check()
            vet.assert_not_called()

    def test_failure(self):
        with (
            patch("subprocess.check_output", side_effect=subprocess.CalledProcessError(2, "gofmt")),
            patch("subprocess.run") as vet,
        ):
            with self.assertRaises(subprocess.CalledProcessError):
                check()
            vet.assert_not_called()

    def test_native_vet(self):
        with (
            patch("subprocess.check_output", return_value=""),
            patch("subprocess.run", side_effect=subprocess.CalledProcessError(3, "go")) as vet,
        ):
            with self.assertRaises(subprocess.CalledProcessError):
                check()
            self.assertEqual(vet.call_args.args[0], ["go", "vet", "-mod=readonly", "./..."])
            options = vet.call_args.kwargs
            self.assertTrue(options["check"])
            self.assertEqual(options["cwd"], ROOT)
            for key, value in dict(GOTOOLCHAIN="local", GOWORK="off", CGO_ENABLED="0").items():
                self.assertEqual(options["env"][key], value)


if __name__ == "__main__":
    unittest.main()
