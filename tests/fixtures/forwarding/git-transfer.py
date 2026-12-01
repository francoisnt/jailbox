#!/usr/bin/env python3
"""Serve a disposable test repository through authorized command forwarding."""

import os
import sys
from pathlib import Path

if len(sys.argv) != 2 or sys.argv[1] not in ("git-upload-pack", "git-receive-pack"):
    sys.exit("unexpected test Git service")

# The host fixture, not the client, selects the repository. Do not use the
# developer's Git configuration or credentials for the test transfer.
repository = os.environ["FORWARDING_TEST_GIT_REPOSITORY"]
environment = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
environment.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
Path(os.environ["FORWARDING_TEST_GIT_PID"]).write_text(str(os.getpid()))
os.execvpe("git", ["git", sys.argv[1][4:], repository], environment)
