"""Check the first engine operation and exemptions for every public core command."""

from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine
from cli_fixture import ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from public_api import surface

QUERY = "version --format {{.Server.Version}}"


class PodmanVersion(Machine):
    def test_commands(self):
        checked = {"up", "exec", "shell"}
        exempt = {
            "--help",
            "--version",
            "config-schema",
            "validate",
            "status",
            "ssh-config",
            "connection-info",
            "portal",
            "project-check",
            "review-prepare",
            "review-apply",
            "stop",
            "reset",
            "--clean",
        }
        self.assertEqual(checked | exempt, {c["Name"] for c in surface()["Jailcore"]})
        trace = self.root / "calls"
        self.env.update(CONVERGENCE_PODMAN_CALLS=str(trace), CONVERGENCE_VERSION="4.3.1")
        refused = checked | {"portal", "connection-info", "review-prepare", "review-apply"}
        for name in sorted(checked | exempt):
            with self.subTest(name=name):
                trace.write_text("")
                if name == "shell":
                    self.command(
                        sys.executable,
                        ROOT / "tests/lib/shell_terminal.py",
                        "--cwd",
                        self.project,
                        "--output",
                        self.root / "shell",
                        "--expect",
                        "refuse",
                        "--",
                        self.core,
                        name,
                    )
                    error = (self.root / "shell.stderr").read_text()
                else:
                    status = None if name in refused else 0
                    args = ["true"] if name == "exec" else []
                    error = self.launch(name, *args, status=status).stderr.decode()
                calls = trace.read_text().splitlines()
                if name in checked:
                    self.assertEqual(calls, [QUERY])
                    self.assertIn("4.3.1", error)
                    self.assertIn("4.9.3", error)
                else:
                    self.assertNotIn(QUERY, calls)
                    if name == "connection-info":
                        self.assertIn("sandbox is absent", error)

    def test_version_errors(self):
        for version, status, message in [
            ("", "0", "read"),
            ("bogus", "0", "read"),
            ("5.0.0", "125", "query"),
        ]:
            with self.subTest(version=version):
                result = self.refuse_up(
                    f"could not {message} Podman version",
                    CONVERGENCE_VERSION=version,
                    CONVERGENCE_VERSION_STATUS=status,
                )
                if status != "0":
                    reason = b"Cannot connect to Podman. Try podman machine start."
                    self.assertEqual(result.stderr.count(reason), 1)
                    self.assertLess(
                        result.stderr.index(reason), result.stderr.index(b"could not query")
                    )
                self.assertFalse(self.state.exists())
                self.assertFalse(any(self.engine.iterdir()))


if __name__ == "__main__":
    unittest.main()
