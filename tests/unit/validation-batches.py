from pathlib import Path
import sys
import unittest
import os
import subprocess

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from wrapper_fixture import Wrapper
from runtime_security import wrapper, ROOT


class Batches(Wrapper):
    def test_runtime(self):
        (self.root / ".github/workflows").mkdir(parents=True)
        (self.root / "Dockerfile").write_text("unchanged\n")
        ssh = self.root / "ssh"
        ssh.write_bytes(
            f"#!{sys.executable} -IB\n".encode()
            + (ROOT / "tests/fixtures/readiness-ssh.py").read_bytes()
        )
        ssh.chmod(0o755)
        subprocess.run(
            wrapper("Decoys", "fixture-config", self.root),
            env=dict(os.environ, READINESS_RUNTIME="true"),
            check=True,
        )
        self.assertEqual(len(self.calls.read_text().splitlines()), 3)


if __name__ == "__main__":
    unittest.main()
