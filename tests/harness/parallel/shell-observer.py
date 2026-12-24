from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

TESTS = Path(__file__).resolve().parents[2]
MARKER = "__jailbox_login_shell__"
with TemporaryDirectory() as directory:
    for expect, stdout, stderr, status, valid in (
        ("allow", MARKER, "", 0, True),
        ("allow", MARKER, "", 42, False),
        ("allow", "truncated", "", 0, False),
        ("refuse", "", "failed", 42, True),
        ("refuse", "executed", "failed", 42, False),
        ("refuse", "", "", 42, False),
        ("refuse", "", "read-only observer attempted mutation", 42, False),
        ("refuse", "", "failed", 0, False),
    ):
        result = subprocess.run(
            [
                sys.executable,
                TESTS / "lib/shell-terminal.py",
                "--cwd",
                directory,
                "--output",
                Path(directory) / "shell",
                "--expect",
                expect,
                "--",
                sys.executable,
                TESTS / "fixtures/shell/observer.py",
                stdout,
                stderr,
                str(status),
            ],
            capture_output=True,
        )
        assert (result.returncode == 0) == valid, result
