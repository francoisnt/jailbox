#!/usr/bin/env python3
"""Simulate extension discovery and require a configured remote launch."""

import os
from pathlib import Path
import sys

if not os.getenv("JAILBOX_E2E_PROJECT") or os.getenv("JAILBOX_E2E_REJECT_EDITOR") == "1":
    sys.exit("unexpected editor invocation")
args = sys.argv[1:]
if len(args) == 3 and args[0] == "--extensions-dir" and args[2] == "--list-extensions":
    print(
        {"code": "ms-vscode-remote.remote-ssh", "codium": "jeanp413.open-remote-ssh"}[
            Path(sys.argv[0]).name
        ]
    )
else:
    if "-F" in args or "--user-data-dir" not in args or "--remote" not in args:
        sys.exit("expected editor profile and remote")
    profile = Path(args[args.index("--user-data-dir") + 1])
    if '"remote.SSH.configFile":' not in (profile / "User/settings.json").read_text():
        sys.exit("missing SSH settings")
    if not args[args.index("--remote") + 1].removeprefix("ssh-remote+"):
        sys.exit("missing container")
    print("stub: editor called")
