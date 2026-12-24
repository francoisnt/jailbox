from pathlib import Path
import sys
import unittest
import subprocess

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine


class Forwarding(Machine):
    def test_lifetime(self):
        state = self.generation.parent / "forwarding"

        def cleanup():
            if state.is_dir():
                state.chmod(0o700)
                subprocess.run([self.core, "stop"], cwd=self.project, env=self.env, check=True)

        self.addCleanup(cleanup)
        self.command("git", "init", "-q", "-b", "main")
        self.command("git", "commit", "-qm", "baseline", "--allow-empty")
        self.env.update(JAILBOX_CONFIG_GIT_RELAY="off")
        self.launch("up")
        self.assertFalse(state.exists())
        self.assertFalse((self.generation / "server/host-commands").exists())
        self.launch("stop")
        self.env.update(JAILBOX_CONFIG_GIT_RELAY="hold")
        self.launch("up")
        self.assertTrue((state / "requests.sock").is_socket())
        before = self.snapshot()
        self.launch("up")
        self.assertEqual(before, self.snapshot())
        self.launch("stop")
        for recovery in ("stop", "--clean"):
            self.launch("up")
            self.command("podman", "rm", "-f", self.name)
            self.launch("status")
            state.chmod(0)
            try:
                result = self.launch(recovery, status=None)
            finally:
                state.chmod(0o700)
            self.assertIn(b"forwarding state", result.stdout + result.stderr)
            self.command("podman", "network", "exists", self.name + "-net")
            self.assertTrue(self.generation.is_dir() and state.is_dir())
            self.launch(recovery)
            self.assertFalse(state.exists())


if __name__ == "__main__":
    unittest.main()
