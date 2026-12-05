#!/usr/bin/env python3
"""Check the process-exit observation used by the runtime Git fixture."""

import runpy
from pathlib import Path
from unittest.mock import patch
from process_identity import identities_gone, running_identity
from relay_cancellation import running_identity as relay_identity, identities_gone as relay_gone


runtime = runpy.run_path(str(Path(__file__).with_name("forwarding-git-cancellation.py")))
assert runtime["running_identity"] is relay_identity is running_identity
assert runtime["identities_gone"] is relay_gone is identities_gone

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


def proc_stat(state, start):
    return "123 (fixture comm)) " + " ".join([state, *(["0"] * 18), start])


with patch.object(Path, "read_text", return_value=proc_stat("S", "100")):
    assert running_identity(123) == "100"
    assert not identities_gone([(123, "100")])
    assert identities_gone([(123, "99")]), "PID reuse was mistaken for a surviving transfer"
with patch.object(Path, "read_text", return_value=proc_stat("Z", "100")):
    assert identities_gone([(123, "100")]), "an exited zombie was mistaken for a surviving transfer"
with patch.object(Path, "read_text", side_effect=[proc_stat("Z", "100"), proc_stat("S", "200")]):
    assert not identities_gone([(123, "100"), (456, "200")]), (
        "one exited process hid a surviving receive-pack"
    )

print(
    "PASS: runtime and relay cancellation distinguish process exit, PID reuse and surviving transfers"
)
