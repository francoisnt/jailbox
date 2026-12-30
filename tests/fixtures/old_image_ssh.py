#!/usr/bin/env python3
"""Run just the editor probe in an old image without installing an obsolete SSH server."""

import os
import sys

if "max_user_watches" not in sys.argv[-1]:
    os.execv(os.environ["REAL_SSH"], sys.argv)

os.execlp("podman", "podman", "exec", os.environ["OLD_CONTAINER"], "/bin/bash", "-c", sys.argv[-1])
