"""Isolated editor workspace for the portable harness."""

import os
from pathlib import Path
import shutil
import tempfile
import unittest
from unittest.mock import patch
from editor.workflows import Editor
from stages import Stage, ROOT


class Fixture(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        # Jailbox refuses state behind a symlink, and macOS reaches /var through one.
        self.logs = Path(tmp.name).resolve()
        env = patch.dict(
            os.environ,
            XDG_CACHE_HOME=str(self.logs),
            XDG_STATE_HOME=str(self.logs),
            JAILBOX_KEEP_FAILED="0",
            JAILBOX_CONFIG_EGRESS_ALLOW_0="stale",
            JAILBOX_CONFIG_EPHEMERAL_HOME="true",
            SMOKE_TRACE=str(self.logs / "trace"),
        )
        env.start()
        self.addCleanup(env.stop)
        for tool in ("codium", "cli"):
            path = self.logs / tool
            shutil.copy(ROOT / "tests/fixtures/editor-smoke/record.py", path)
            path.chmod(0o755)
        ledger = self.logs / "ledger"
        ledger.touch()
        self.stage = Stage("egress", self.logs, ledger)
        self.case = Editor(self.stage, self.logs / "codium", 1)
        self.addCleanup(shutil.rmtree, self.case.root, ignore_errors=True)
        self.case.fixture()
        self.case.clone.mkdir(parents=True)
        marker = ".jailbox-editor-run-id"
        shutil.copy(self.case.root / marker, self.case.clone / marker)
