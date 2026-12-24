#!/usr/bin/env python3
"""Simulate a failed release inspection even when Git emitted partial data."""

import os
import sys

operation = "selected" if sys.argv[1:4] == ["rev-parse", "--verify", "--quiet"] else sys.argv[1]
if operation == os.environ["FAIL_GIT"]:
    print(os.environ["PARTIAL"], end="")
    sys.exit(42)
os.execv(os.environ["REAL_GIT"], sys.argv)
