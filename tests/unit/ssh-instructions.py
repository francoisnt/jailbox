from pathlib import Path
import sys
import unittest
import os

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project


class Instructions(Project):
    def test_safe_include(self):
        tools = self.root / "bin"
        tools.mkdir()
        self.env.update(PATH=str(tools), JAILBOX_CONFIG_UNKNOWN="invalid")
        config = self.state / "jailbox/projects" / self.name[-12:] / "ssh-generation/ssh_config"

        def observe():
            output = self.launch("ssh-config").stdout.decode()
            self.assertIn(f'Include "{config}"', output)
            self.assertIn("does not establish safe attachment", output)
            self.assertNotRegex(output, r"HostName|remote\.SSH\.configFile")
            return output

        self.assertIn("exists: no", observe())
        config.parent.mkdir(parents=True)
        config.write_text(f'Match exec "touch {self.root}/injected"\n')
        self.assertIn("exists: yes", observe())
        self.assertFalse((self.root / "injected").exists())
        config.unlink()
        config.mkdir()
        observe()
        config.rmdir()
        config.symlink_to("nonexistent")
        observe()
        config.unlink()
        os.mkfifo(config)
        observe()
        for suffix in "$%*?[\t\n":
            with self.subTest(suffix=suffix):
                output = self.launch(
                    "ssh-config", env={"XDG_STATE_HOME": str(self.root / suffix)}
                ).stdout.decode()
                self.assertIn("cannot be represented safely", output)
                self.assertNotRegex(output, r"(?m)^  Include ")
        self.launch("ssh-config", "extra", status=None)


if __name__ == "__main__":
    unittest.main()
