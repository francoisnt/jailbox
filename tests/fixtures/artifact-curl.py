#!/usr/bin/env python3
"""Model curl writing a complete or interrupted response before returning."""

import os
import shutil
import signal
import sys
import time

options = sys.argv[1:-3]
for key, value in (
    ("--proto", "=https"),
    ("--proto-redir", "=https"),
    ("--connect-timeout", "15"),
    ("--max-time", "300"),
    ("--retry", "2"),
):
    assert options[options.index(key) + 1] == value
assert "--fail" in options and "--location" in options
assert sys.argv[-3:-1] == ["https://nightly.link/org/project/actions/artifacts/42.zip", "--output"]
shutil.copyfile(os.environ["ARCHIVE"], sys.argv[-1])
if os.environ.get("INTERRUPT_DOWNLOAD") == "1":
    os.kill(os.getppid(), signal.SIGTERM)
    time.sleep(10)
status = int(os.environ.get("DOWNLOAD_STATUS", "0"))
if status == 22:
    print("curl: (22) HTTP 500", file=sys.stderr)
sys.exit(status)
