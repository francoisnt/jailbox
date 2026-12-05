#!/usr/bin/env python3
"""Check that disconnecting or interrupting a sandbox transfer ends its host Git process."""

import os
import select
import subprocess
import sys
import time
from pathlib import Path

from process_identity import identities_gone, running_identity


def check(config, container, pid_file):
    pid_file.unlink(missing_ok=True)
    with subprocess.Popen(
        [
            "ssh",
            "-T",
            "-F",
            config,
            container,
            "cd /home/jailbox/project/forward-git-client && "
            "exec git-transfer-fixture git-upload-pack",
        ],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
    ) as client:
        try:
            # Leave stdin open: upload-pack advertises its refs and waits for
            # the client to request objects. This tests interruption rather
            # than successful EOF after a completed Git operation.
            if not select.select([client.stdout], [], [], 10)[0]:
                raise RuntimeError("Git advertisement timed out")
            if not os.read(client.stdout.fileno(), 4):
                raise RuntimeError("Git transfer exited before advertising")
            pid = int(pid_file.read_text())
            identity = running_identity(pid)
            if identity is None:
                raise RuntimeError("Git transfer exited before interruption")
        finally:
            client.terminate()
            try:
                client.wait(timeout=5)
            except subprocess.TimeoutExpired:
                client.kill()
                client.wait(timeout=5)

    deadline = time.monotonic() + 10
    while not identities_gone([(pid, identity)]):
        if time.monotonic() >= deadline:
            raise RuntimeError("host Git transfer survived client interruption")
        time.sleep(0.05)


if __name__ == "__main__":
    check(sys.argv[1], sys.argv[2], Path(sys.argv[3]))
