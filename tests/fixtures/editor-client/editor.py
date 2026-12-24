#!/usr/bin/env python3
"""Record discovery and launch separately, preserving the exact argument bytes."""

import os
from pathlib import Path
import sys

name = Path(sys.argv[0]).name
extension = {"code": "ms-vscode-remote.remote-ssh", "codium": "jeanp413.open-remote-ssh"}[name]
args = sys.argv[1:]
trace = os.environ["FAKE_TRACE"]
assert args[0] == "--extensions-dir"
with open(trace, "a") as stream:
    if len(args) == 3 and args[2] == "--list-extensions":
        print("inventory:" + name, file=stream)
        Path(trace + ".inventory-dir").write_text(args[1])
        print(os.environ.get("FAKE_INVENTORY", extension))
        sys.exit(int(os.getenv("FAKE_INVENTORY_STATUS", "0")))
    assert len(args) == 7 and args[2] == "--user-data-dir" and args[4] == "--remote"
    print("launch:" + name, file=stream)
    Path(trace + ".argv").write_bytes(b"".join(os.fsencode(arg) + b"\0" for arg in args))
    sys.exit(int(os.getenv("FAKE_EDITOR_STATUS", "0")))
