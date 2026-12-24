"""Retain both streams and stop setup immediately if applying updates fails."""

from pathlib import Path
import os
import shutil
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[3]
with TemporaryDirectory() as directory:
    root = Path(directory)
    for name in ("tests/ci/editor-gate.sh", "tests/lib/logging.sh"):
        path = root / name
        path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy(ROOT / name, path)
    (root / "scripts").mkdir()
    (root / "scripts/apply-updates.py").write_text(
        'import os, sys\nprint("Update:", *sys.argv[1:])\nsys.exit(int(os.environ["UPDATE_STATUS"]))\n'
    )
    (root / "tests/ci/setup-linux.sh").write_text(
        'echo "Setup: $*"\necho "Setup diagnostic" >&2\nexit "$SETUP_STATUS"\n'
    )
    for update, setup in ((0, 0), (0, 42), (37, 0)):
        result = subprocess.run(
            ["bash", root / "tests/ci/editor-gate.sh", "setup", "CODE_VERSION=fixture"],
            env=dict(os.environ, UPDATE_STATUS=str(update), SETUP_STATUS=str(setup)),
            stdout=subprocess.PIPE,
        )
        assert result.returncode == (update or setup), result
        assert result.stdout == (root / "testlog/ci-setup/editor/setup.log").read_bytes()
        assert b"Update: CODE_VERSION=fixture" in result.stdout
        if update:
            assert b"Setup:" not in result.stdout
        else:
            assert (
                b"Setup: --with-editors" in result.stdout and b"Setup diagnostic" in result.stdout
            )
