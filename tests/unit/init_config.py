from pathlib import Path
import sys
import unittest
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project


class Init(Project):
    def test_init(self):
        tools = self.root / "bin"
        tools.mkdir()
        for name in ("bash", "dirname", "readlink"):
            (tools / name).symlink_to(shutil.which(name))
        (self.root / "checkout").symlink_to(self.frontend)
        (tools / "jailbox").symlink_to("../checkout")
        for option in ("--help", "init"):
            result = self.command("jailbox", option, env={"PATH": str(tools)})
        self.assertRegex(result.stdout, b"git init.*review.*first commit")
        self.assertFalse((self.project / ".git").exists())
        config = self.project / "jailbox.conf"
        original = config.read_bytes()
        self.assertIn(b"READONLY_PATHS=", original.splitlines())
        self.command(self.frontend, "init", status=None)
        self.assertEqual(config.read_bytes(), original)
        config.unlink()
        self.command(self.frontend, "--config", "elsewhere", "init", status=None)
        self.assertFalse(config.exists())


if __name__ == "__main__":
    unittest.main()
