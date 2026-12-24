#!/usr/bin/env python3
"""Fail just the inspection of an existing installation target."""

import os
import sys

if sys.argv[1] == os.environ["FIND_FAILURE_TARGET"]:
    sys.stdout.write(os.environ["PARTIAL"])
    sys.exit(42)
os.execv(os.environ["REAL_FIND"], sys.argv)
