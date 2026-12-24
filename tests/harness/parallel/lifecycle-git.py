from pathlib import Path
import sys
import unittest
import os
import subprocess
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle.fixture import Fixture


class Identity(Observer):
    def test_git(self):
        tool = self.root / "podman"
        tool.write_text(
            '#!/bin/sh\ncase "$*" in "container exists "*) exit 1;; *) exit 97;; esac\n'
        )
        tool.chmod(0o755)
        for configured in (False, True):
            home = self.root / str(configured)
            home.mkdir()
            config = home / ".gitconfig"
            original = "[user]\nname = Real User\nemail = real@example.invalid\n"
            if configured:
                config.write_text(original)
            with patch.dict(
                os.environ,
                HOME=str(home),
                PATH=f"{self.root}:{os.environ['PATH']}",
                XDG_CONFIG_HOME=str(home / "config"),
                GIT_CONFIG_GLOBAL=str(config),
                GIT_CONFIG_NOSYSTEM="1",
                GIT_CONFIG_COUNT="1",
                GIT_CONFIG_KEY_0="user.name",
                GIT_CONFIG_VALUE_0="Inherited",
                GIT_CONFIG_PARAMETERS="'user.email=inherited@example.invalid'",
            ):
                for key, value in (("name", "Inherited"), ("email", "inherited@example.invalid")):
                    self.assertEqual(
                        subprocess.check_output(
                            ["git", "config", "--get", "user." + key], cwd=home, text=True
                        ).strip(),
                        value,
                    )
                f = Fixture(home, home, home / "ledger")
                f.ledger.touch()
                f.setup(ROOT / "src/libexec/jailbox-core")
                self.assertEqual(f.git("config", "--get", "user.name"), "Jailbox Test")
                self.assertEqual(
                    f.git("config", "--get", "user.email"), "jailbox-test@example.invalid"
                )
                self.assertEqual(config.exists(), configured)
                if configured:
                    self.assertEqual(config.read_text(), original)


if __name__ == "__main__":
    unittest.main()
