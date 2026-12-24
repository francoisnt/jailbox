#!/usr/bin/env python3
"""Simulate installer failures at the copy, publish and command-link boundaries."""

from pathlib import Path
import os
import sys

tool = Path(sys.argv[0]).name
args = sys.argv[1:]
if tool == "uname":
    print(os.environ[{"-s": "TEST_OS", "-m": "TEST_ARCH"}[args[0]]])
elif tool == "cp":
    (Path(args[-1]) / "partial").write_text("partial\n")
    sys.exit(42)
elif tool == "mv":
    source = Path(args[0])
    if (source / ".jailbox-install").is_file() and not (source / "preserved").exists():
        sys.exit(23)
    os.execv("/bin/mv", sys.argv)
elif tool == "ln":
    if not args[-1].endswith(("/git-remote-jailbox", "/jailcore", "/new/jailbox")):
        sys.exit(24)
    os.execv("/bin/ln", sys.argv)
else:
    sys.exit("unexpected installer tool")
