"""Retry the same pinned extension only after a failed installation."""

from pathlib import Path
import os
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[3]
args = ["--install-extension", "ms-vscode-remote.remote-ssh@0.1.2", "--force"]
with TemporaryDirectory() as directory:
    tools = Path(directory)
    for name in ("code", "sleep"):
        tool = tools / name
        tool.write_text(
            '#!/bin/sh\necho "${0##*/} $*" >> calls\n'
            + (
                'if [ "$(grep -c "^code " calls)" -le "$FAILURES" ]; then exit 42; fi\n'
                if name == "code"
                else ""
            )
        )
        tool.chmod(0o755)
    for failures in (0, 2, 3):
        calls = tools / "calls"
        calls.write_text("")
        result = subprocess.run(
            [
                "bash",
                "-c",
                'source "$1" && shift && install_extension_with_retry "$@"',
                "bash",
                ROOT / "tests/ci/setup-common.sh",
                "code",
                *args,
            ],
            cwd=tools,
            env=dict(os.environ, PATH=f"{tools}:{os.environ['PATH']}", FAILURES=str(failures)),
        )
        assert result.returncode == (42 if failures == 3 else 0), result
        install = "code " + " ".join(args)
        assert calls.read_text().splitlines() == (
            [install, "sleep 5", install, "sleep 10", install] if failures else [install]
        )
