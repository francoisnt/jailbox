"""Capture file policy at the public core boundary for shell integration fixtures."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

root = Path(__file__).resolve().parents[2]
project, selected = sys.argv[1:]
with tempfile.TemporaryDirectory() as tmp:
    runtime = Path(tmp)
    (runtime / "libexec").mkdir()
    cli = runtime / "libexec/jailbox"
    shutil.copy(root / "src/libexec/jailbox", cli)
    shutil.copy(root / "tests/fixtures/frontend-core.py", runtime / "jailcore")
    (runtime / "jailcore").chmod(0o700)
    output = runtime / "policy"
    subprocess.run(
        [cli, "--config", selected, "validate"],
        cwd=project,
        env=dict(
            os.environ, FRONTEND_TEST_CALLS=str(runtime / "calls"), FRONTEND_TEST_ENV=str(output)
        ),
        check=True,
    )
    for entry in output.read_bytes().split(b"\0"):
        if entry.startswith(b"JAILBOX_CONFIG_"):
            sys.stdout.buffer.write(entry + b"\0")
