from pathlib import Path
import os
import shutil
import tempfile
from unittest.mock import patch
import unittest
from stages import Stage, ROOT


class Wrapper(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.stage = Stage("debian", self.root)
        podman = self.root / "podman"
        shutil.copy(ROOT / "tests/fixtures/wrapper-podman.py", podman)
        podman.chmod(0o755)
        self.calls = self.root / "calls"
        env = patch.dict(
            os.environ,
            PATH=f"{self.root}:{os.environ['PATH']}",
            WRAPPER_FIXTURE=str(self.root),
            SOURCE=str(ROOT),
            READINESS_REPLY="ok\n",
            READINESS_CALLS=str(self.calls),
        )
        env.start()
        self.addCleanup(env.stop)
