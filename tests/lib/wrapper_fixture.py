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
        shutil.copy(ROOT / "tests/fixtures/wrapper_podman.py", podman)
        podman.chmod(0o755)
        env = patch.dict(
            os.environ,
            PATH=f"{self.root}:{os.environ['PATH']}",
            WRAPPER_FIXTURE=str(self.root),
            SOURCE=str(ROOT),
        )
        env.start()
        self.addCleanup(env.stop)
