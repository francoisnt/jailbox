from pathlib import Path
import sys
import unittest
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project
from cli_fixture import ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from public_api import surface, command_names


class Dispatch(Project):
    def test_local(self):
        tool = self.root / "tool"
        frontend = tool / "libexec/jailbox"
        frontend.parent.mkdir(parents=True)
        shutil.copy(ROOT / "src/libexec/jailbox", frontend)
        assets = tool / "host/frontend"
        assets.mkdir(parents=True)
        for template in (ROOT / "src/host/frontend").glob("*.template"):
            shutil.copy(template, assets)
        self.assertIn(b"--no-editor", self.command(frontend, "--help").stdout)
        failure = self.command(frontend, "init", status=None)
        self.assertIn(b"scripts/build-programs.sh", failure.stderr)
        self.assertFalse((self.project / "jailbox.conf").exists())
        shutil.copytree(ROOT / "src/libexec/images", frontend.parent / "images")
        self.command(frontend, "init")
        self.assertEqual(
            (self.project / "Containerfile").read_bytes(),
            (frontend.parent / "images/Containerfile.template").read_bytes(),
        )
        self.assertTrue((self.project / "jailbox.conf").is_file())
        for arg in ("$(touch forbidden)", "x[$(touch forbidden)]", "--unknown"):
            self.command(frontend, arg, status=2)
            self.assertFalse((self.project / "forbidden").exists())
        for args in [
            ("--config", "one", "--config", "two"),
            ("--no-editor", "--config", "one"),
            ("--config",),
            ("--no-editor", "extra"),
        ]:
            self.command(frontend, *args, status=2)
        for name in command_names(surface(), "frontend"):
            if name not in {"--no-editor", "validate", "exec", "shell"}:
                result = self.command(frontend, "--config", "selected.conf", name, status=2)
                self.assertIn(f"--config cannot be used with {name}", result.stderr.decode())
        self.command(frontend, "--help", env={"EDITOR": "invalid", "JAILBOX_EDITOR": "invalid"})

    def test_core(self):
        core = self.root / "jailcore"
        shutil.copy(self.core, core)
        self.assertNotIn(b"EDITOR", self.command(core, "config-schema").stdout)
        for name, error in [
            ("nonexistent", 'unknown command "nonexistent"'),
            ("validate", "unexpected argument: misleading"),
        ]:
            result = self.command(core, name, "misleading", status=2)
            self.assertFalse(result.stdout)
            self.assertRegex(result.stderr, rb"(?m)^Usage: jailcore ")
            self.assertIn("Error: " + error, result.stderr.decode().splitlines())


if __name__ == "__main__":
    unittest.main()
