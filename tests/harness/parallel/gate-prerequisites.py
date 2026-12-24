"""Check gate requirements independently of what's installed on this machine."""

import os
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import gates


class Prerequisites(unittest.TestCase):
    def check_tools(self, gate, tools):
        with patch("gates.shutil.which", side_effect=lambda name: name in tools):
            gates.prerequisites([gate], [gate])
        for missing in tools:
            with (
                self.subTest(gate=gate, missing=missing),
                patch(
                    "gates.shutil.which", side_effect=lambda name: name in tools and name != missing
                ),
                self.assertRaisesRegex(ValueError, f"{missing} is required"),
            ):
                gates.prerequisites([gate], [gate])

    @patch("gates.host_os", return_value="Linux")
    @patch("gates.subprocess.check_output", return_value="git version 2.34")
    def test_tools(self, _git, _os):
        # No Podman on the simulated dev and portable hosts.
        for gate, tools in {
            "dev": "shellcheck git ruff",
            "lint": "shellcheck ruff",
            "portable": "shellcheck",
            "runtime": "podman",
            "matrix": "podman setsid ssh ssh-keygen git",
            "relay": "podman git ssh ssh-agent ssh-add ssh-keygen openssl",
        }.items():
            self.check_tools(gate, {"python3", "go", *tools.split()})
        with patch.dict(os.environ, {"DISPLAY": ":fixture", "JAILBOX_EDITOR": "code"}):
            for missing in ("python3", "go", "podman"):
                with (
                    patch("gates.shutil.which", side_effect=lambda name: name != missing),
                    self.assertRaisesRegex(ValueError, f"{missing} is required"),
                ):
                    gates.prerequisites(["editor"], ["editor"])

    @patch("gates.shutil.which", return_value=True)
    def test_relay(self, _which):
        with (
            patch("gates.host_os", side_effect=OSError()),
            self.assertRaisesRegex(ValueError, "determine host OS"),
        ):
            gates.relay_prerequisites()
        with (
            patch("gates.host_os", return_value="Darwin"),
            self.assertRaisesRegex(ValueError, "Linux is required"),
        ):
            gates.relay_prerequisites()
        with patch("gates.host_os", return_value="Linux"):
            for version in ("2.33.9", "1.99.9", "unknown version", "2.34bad"):
                with (
                    patch("gates.subprocess.check_output", return_value=f"git version {version}"),
                    self.assertRaisesRegex(ValueError, "Git 2.34"),
                ):
                    gates.relay_prerequisites()
            for version in ("2.34", "2.34.0", "3.0.0", "2.39.5 (Apple Git-154)"):
                with patch("gates.subprocess.check_output", return_value=f"git version {version}"):
                    gates.relay_prerequisites()
            with (
                patch(
                    "gates.subprocess.check_output",
                    side_effect=subprocess.CalledProcessError(42, "git"),
                ),
                self.assertRaisesRegex(ValueError, "determine host Git"),
            ):
                gates.relay_prerequisites()

    @patch("gates.host_os", return_value="Linux")
    @patch.dict(os.environ, {}, clear=True)
    def test_editor(self, _os):
        tools = {"podman"}
        with patch("gates.shutil.which", side_effect=lambda name: name in tools):
            with self.assertRaisesRegex(ValueError, "VSCodium or VS Code"):
                gates.editor_prerequisites([])
            os.environ["JAILBOX_EDITOR"] = "other"
            with self.assertRaisesRegex(ValueError, "invalid JAILBOX_EDITOR"):
                gates.editor_prerequisites([])
            os.environ["JAILBOX_EDITOR"] = "code"
            with self.assertRaisesRegex(ValueError, "not installed"):
                gates.editor_prerequisites([])
            del os.environ["JAILBOX_EDITOR"]
            tools.update(("codium", "code"))
            with self.assertRaisesRegex(ValueError, "graphical display"):
                gates.editor_prerequisites([])
            tools.add("xvfb-run")
            with (
                patch("os.execlp", side_effect=SystemExit) as launch,
                self.assertRaises(SystemExit),
            ):
                gates.editor_prerequisites(["lint", "editor"])
            launch.assert_called_once_with(
                "xvfb-run", "xvfb-run", "-a", str(gates.ROOT / "tests/run"), "lint", "editor"
            )
            with self.assertRaisesRegex(ValueError, "graphical display"):
                gates.editor_prerequisites([])
            os.environ["WAYLAND_DISPLAY"] = "fixture"
            self.assertEqual(gates.editor_prerequisites([]), "codium")


if __name__ == "__main__":
    unittest.main()
