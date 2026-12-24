#!/usr/bin/env python3
import os
import sys

with open(os.environ["LINT_INVOCATIONS"], "a") as stream:
    print(*sys.argv[1:], file=stream)
