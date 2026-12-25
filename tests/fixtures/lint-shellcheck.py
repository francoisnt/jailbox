#!/usr/bin/env python3
import os
import sys

with open(os.environ["LINT_INVOCATIONS"], "a") as stream:
    print(*sys.argv[1:], file=stream)

if marker := os.environ.get("LINT_PID"):
    import time

    with open(marker, "w") as stream:
        print(os.getpid(), file=stream)
    time.sleep(30)
