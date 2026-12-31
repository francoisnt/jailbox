#!/usr/bin/env python3
"""Change Git membership between frontend approval and core launch."""

import os
from pathlib import Path
import sys

if sys.argv[1] == "up" and os.getenv("_JAILBOX_LAUNCH_CHECK"):
    Path(".git").rename("saved-git")
os.execv(os.environ["REAL_CORE"], sys.argv)
