#!/usr/bin/env python3
"""Check the process-exit observation used by the runtime Git fixture."""

import runpy
from pathlib import Path
from unittest.mock import patch


running_identity = runpy.run_path(
    str(Path(__file__).with_name("forwarding-git-cancellation.py"))
)["running_identity"]

for error in (FileNotFoundError, ProcessLookupError):
    with patch.object(Path, "read_text", side_effect=error):
        assert running_identity(123) is None, error

with patch.object(Path, "read_text", side_effect=PermissionError):
    try:
        running_identity(123)
    except PermissionError:
        pass
    else:
        raise AssertionError("an observation failure was mistaken for process exit")

print("PASS: Git cancellation recognizes both process-exit races without masking other errors")
