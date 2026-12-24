"""Exercise the release gate's real setup and test entry points with isolated installers."""

from pathlib import Path
import os
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[3]
with TemporaryDirectory() as directory:
    root = Path(directory)
    for name in (
        "tests/ci/editor-gate.py",
        "tests/ci/ci_step.py",
        "tests/ci/setup.py",
        "tests/lib/gates.py",
        "tests/lib/portable.py",
        "tests/lib/runner_log.py",
        "tests/lib/workers.py",
        "scripts/lib/dependency_updates.py",
    ):
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy(ROOT / name, path)
    ci = root / "tests/ci"
    for module in ("host_setup.py", "apply_updates.py"):
        shutil.copy(ROOT / "tests/fixtures/ci_setup.py", ci / module)
    gate = [sys.executable, ci / "editor-gate.py"]
    for update, setup in ((0, 0), (0, 42), (37, 0)):
        result = subprocess.run(
            [*gate, "setup", "CODE_VERSION=1.2.3 REMOTE_SSH_VERSION=0.1.0"],
            env=dict(os.environ, UPDATE_STATUS=str(update), SETUP_STATUS=str(setup)),
            stdout=subprocess.PIPE,
        )
        assert result.returncode == (update or setup), result
        assert result.stdout == (root / "testlog/ci-setup/editor/setup.log").read_bytes()
        assert b"Update: 1.2.3" in result.stdout
        if update:
            assert b"Setup:" not in result.stdout
        else:
            assert b"Setup: linux True" in result.stdout and b"Setup diagnostic" in result.stdout
    runner = root / "tests/run"
    runner.write_text('#!/bin/sh\necho "$1 $JAILBOX_EDITOR"\nexit "$TEST_STATUS"\n')
    runner.chmod(0o755)
    for editor in ("code", "codium"):
        for status in (0, 42):
            result = subprocess.run(
                [*gate, "test"],
                env=dict(os.environ, JAILBOX_EDITOR=editor, TEST_STATUS=str(status)),
                capture_output=True,
                text=True,
            )
            assert result.returncode == status, result
            assert result.stdout == f"editor {editor}\n"
