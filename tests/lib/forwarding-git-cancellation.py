#!/usr/bin/env python3
"""Check that disconnecting or interrupting a sandbox transfer ends its host Git process."""

import os
import select
import shlex
import subprocess
import sys
import time
from pathlib import Path


def running_identity(pid):
    try:
        stat = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    except FileNotFoundError:
        return None
    # An exited child may briefly remain a zombie. Use start time rather than
    # just the PID so that PID reuse does not turn success into failure.
    return stat[19] if stat[0] != "Z" else None


def check(config, container, pid_file):
    pid_file.unlink(missing_ok=True)
    with subprocess.Popen(
        ["ssh", "-T", "-F", config, container,
         "cd /home/jailbox/project/forward-git-client && "
         "exec git-transfer-fixture git-upload-pack"],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE,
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
    while running_identity(pid) == identity:
        if time.monotonic() >= deadline:
            raise RuntimeError("host Git transfer survived client interruption")
        time.sleep(0.05)


def check_relay(config, container, upstream, pid_file):
    """Interrupt a normal push while its disposable destination is waiting."""
    hook = upstream / "hooks" / "pre-receive"
    if hook.exists():
        raise RuntimeError("fixture already has a pre-receive hook")
    pid_file.unlink(missing_ok=True)
    hook.write_text(
        "#!/bin/sh\nprintf '%s\\n' \"$$\" > " + shlex.quote(str(pid_file))
        + "\nsleep 60\nexit 1\n"
    )
    hook.chmod(0o700)
    try:
        with subprocess.Popen(
            ["ssh", "-tt", "-F", config, container,
             "cd /home/jailbox/project && exec git push origin HEAD:refs/heads/cancelled"],
            stdin=subprocess.PIPE, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
        ) as client:
            deadline = time.monotonic() + 15
            try:
                while not pid_file.exists() or not pid_file.read_text().strip():
                    if client.poll() is not None or time.monotonic() >= deadline:
                        raise RuntimeError("relay push did not reach the disposable destination")
                    time.sleep(0.05)
                pid = int(pid_file.read_text())
                identity = running_identity(pid)
                if identity is None:
                    raise RuntimeError("destination stopped before interruption")
                # Interrupt the remote foreground process group, as a user
                # pressing Ctrl-C would. Killing a non-PTY SSH client alone
                # need not terminate a silent remote command.
                client.stdin.write(b"\x03")
                client.stdin.flush()
                try:
                    status = client.wait(timeout=10)
                except subprocess.TimeoutExpired as exc:
                    raise RuntimeError("sandbox push did not exit after Ctrl-C") from exc
                if status == 0:
                    raise RuntimeError("interrupted sandbox push reported success")
            finally:
                if client.poll() is None:
                    client.terminate()
                    try:
                        client.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        client.kill()
                        client.wait(timeout=5)
        deadline = time.monotonic() + 10
        while running_identity(pid) == identity:
            if time.monotonic() >= deadline:
                raise RuntimeError("relay destination process survived cancellation")
            time.sleep(0.05)
    finally:
        hook.unlink()


if __name__ == "__main__":
    if len(sys.argv) == 5:
        check_relay(sys.argv[1], sys.argv[2], Path(sys.argv[3]), Path(sys.argv[4]))
    else:
        check(sys.argv[1], sys.argv[2], Path(sys.argv[3]))
