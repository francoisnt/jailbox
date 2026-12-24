#!/usr/bin/env python3
"""A command with an optional writer in the same process group."""

import os
from pathlib import Path
import subprocess
import sys
import time

if sys.argv[1] == "write":
    # Bound the mutation even if the group kill is broken.
    with open("writes", "a") as stream:
        for _ in range(20):
            print("active", file=stream, flush=True)
            time.sleep(0.05)
    sys.exit()

token = os.environ["TOKEN"]
print("output", token, flush=True)
if token == "early":
    sys.exit(7)
if token == "timeout":
    time.sleep(30)
if token == "writer":
    child = subprocess.Popen(
        [sys.executable, __file__, "write"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL
    )
    while not Path("writes").exists() or not Path("writes").stat().st_size:
        if child.poll() is not None:
            sys.exit(8)
        time.sleep(0.01)
    token = "ready"

Path(os.environ["LIFECYCLE_READY"]).write_text(token + "\n")
Path(os.environ["LIFECYCLE_RELEASE"]).read_bytes()
