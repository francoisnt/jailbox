#!/usr/bin/env python3
"""Capture the exact machine configuration delegated for validation."""

import os
from pathlib import Path
import sys

if sys.argv[1:] == ["--version"]:
    print("jailbox dev")
    sys.exit()
if sys.argv[1:] != ["validate"]:
    sys.exit(97)
with open(os.environ["FRONTEND_TEST_CALLS"], "a") as trace:
    print("validate", file=trace)
Path(os.environ["FRONTEND_TEST_ENV"]).write_bytes(
    b"".join(k + b"=" + v + b"\0" for k, v in os.environb.items())
)
if text := os.getenv("FRONTEND_TEST_STDOUT"):
    print(text)
sys.exit(int(os.getenv("FRONTEND_TEST_STATUS", "0")))
