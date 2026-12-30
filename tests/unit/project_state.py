from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project


class Layout(Project):
    def test_instructions(self):
        config = self.state / "jailbox/projects" / self.name[-12:] / "ssh-generation/ssh_config"
        self.assertIn(f'Include "{config}"', self.launch("ssh-config").stdout.decode())
        self.assertFalse(self.state.exists())


if __name__ == "__main__":
    unittest.main()
