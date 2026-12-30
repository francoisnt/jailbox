#!/usr/bin/env python3
"""Require ownership before forwarding the real streams to the shell or exec."""

import os
from pathlib import Path
import sys

owners = Path(os.environ["LIFECYCLE_POOL_LEDGER"]).read_text().splitlines()
assert any(line.startswith(f"owner {os.getpid()} ") for line in owners)
if sys.argv[1] == "shell":
    assert os.isatty(0) and os.isatty(1)
    os.execlp("bash", "bash", "--noprofile", "--norc", "-il")
assert sys.argv[1] == "exec"
args = sys.argv[2:]
if args[:1] == ["--"]:
    args = args[1:]
os.execvp(args[0], args)
