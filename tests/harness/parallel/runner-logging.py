"""The console shortens timestamps while CI retains full UTC progress records."""

from io import BytesIO
from pathlib import Path
import sys
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from runner_log import Log

records = [
    b"[2000-01-02T03:04:05Z] Progress: Portable: 1/2 complete",
    b"[2000-01-02T03:04:06Z] PASS  suite",
    b"[2000-01-02T03:04:07Z] Progress complete: finished",
]
for terminal in (False, True):
    capture = BytesIO()
    with patch("sys.stdout") as console, patch("shutil.get_terminal_size") as size:
        size.return_value.columns = 100
        console.buffer = BytesIO()
        log = Log(capture)
        log.terminal = terminal
        for record in records:
            log.line(record)
        output = console.buffer.getvalue()
    assert capture.getvalue() == b"\n".join(records) + b"\n"
    assert b"[03:04:06] PASS  suite\n" in output
    assert output.endswith(b"[03:04:07] finished\n")
    if terminal:
        assert b"\r\033[2K" in output
        assert b"[03:04:05] Portable: 1/2 complete" in output
    else:
        assert b"\r" not in output
        assert b"[03:04:05] Progress: Portable: 1/2 complete\n" in output
