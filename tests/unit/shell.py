from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine
from cli_fixture import ROOT


class Shell(Machine):
    def test_terminal(self):
        self.launch("up")
        before = self.snapshot()
        self.log.write_bytes(b"")

        def terminal(*args, allow=False, pipe=None, env=None):
            options = [] if allow else ["--expect", "refuse"]
            if pipe:
                options.append(f"--{pipe}-pipe")
            self.command(
                sys.executable,
                ROOT / "tests/lib/shell-terminal.py",
                "--cwd",
                self.project,
                "--output",
                self.root / "shell",
                *options,
                "--",
                self.core,
                *args,
                env=env,
            )
            return (self.root / "shell.stderr").read_text()

        for stream in ("stdin", "stdout"):
            self.assertIn(
                "requires a terminal on both stdin and stdout", terminal("shell", pipe=stream)
            )
        for arg in ("--", "--help", "command", ""):
            self.assertIn("unexpected argument", terminal("shell", arg))
        self.assertIn('unknown command "--config"', terminal("--config", "missing", "shell"))
        (self.project / "jailbox.conf").write_text("not valid file configuration\n")
        home = self.root / "host-home"
        home.mkdir()
        (home / ".bash_profile").write_text("exit 93\n")
        terminal("shell", allow=True, env={"HOME": str(home)})
        error = terminal("shell", env={"JAILBOX_CONFIG_DEV_IMAGE": "private-image-value"})
        self.assertIn("JAILBOX_CONFIG_DEV_IMAGE", error)
        self.assertNotIn("private-image-value", error)
        self.assertIn(
            "No such file or directory",
            terminal("shell", env={"CONVERGENCE_SHELL_DIRECTORY": str(self.root / "missing")}),
        )
        self.assert_unchanged(before)
        self.assertRegex(self.launch("--help").stdout, b"shell.*Open an interactive login shell")


if __name__ == "__main__":
    unittest.main()
