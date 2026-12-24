#!/usr/bin/env python3
import os
import sys

command = "/usr/local/lib/jailbox/jailbox-container dev readiness mounts"
if sys.argv[-1] != command:
    sys.exit(99)
os.execlp("podman", "podman", "exec", "-i", os.environ["RUNTIME_MOUNT_PROBE"], *command.split())
