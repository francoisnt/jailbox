#!/usr/bin/env python3
"""Reject the local push or advance the fixture history concurrently."""

import os
from pathlib import Path
import subprocess
import sys

with open(os.environ["PUSH_LOG"], "a") as log:
    print("push", file=log)
if os.environ["PUSH_MODE"] == "reject":
    sys.exit("Fixture policy rejected this push.")
marker = Path(os.environ["PUSH_MOVED"])
if not marker.exists():
    marker.touch()
    env = os.environ.copy()
    for key in ("GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_PREFIX"):
        env.pop(key, None)
    for args in (
        ["commit", "--allow-empty", "-m", "Concurrent fixture commit"],
        ["push", "origin", "compatibility"],
    ):
        subprocess.run(["git", *args], cwd=env["PUSH_OTHER"], env=env, check=True)
