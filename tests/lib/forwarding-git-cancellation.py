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
    except (FileNotFoundError, ProcessLookupError):
        # The process can vanish before opening stat (ENOENT) or while
        # reading an already opened procfs entry (ESRCH).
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


def check_relay_push(config, container, upstream, pid_file, disconnect=False):
    """Interrupt a push while its disposable destination is waiting."""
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
        remote = "'ext::/tmp/jailbox-relay-disconnect/client %S'" if disconnect else "origin"
        branch = "disconnected" if disconnect else "cancelled"
        with pid_file.with_suffix(f".{branch}.log").open("wb") as output, subprocess.Popen(
            ["ssh", "-T" if disconnect else "-tt", "-F", config, container,
             f"cd /home/jailbox/project && exec git push {remote} HEAD:refs/heads/{branch}"],
            stdin=subprocess.PIPE, stdout=output, stderr=subprocess.STDOUT,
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
                if disconnect:
                    # The fixture records the PID before exec, so this targets
                    # only its own actual relay client, not the SSH connection
                    # or other processes in the container.
                    subprocess.run(
                        ["ssh", "-T", "-F", config, container, "sh -s"],
                        input=b'''set -eu
pid=$(cat /tmp/jailbox-relay-disconnect/pid)
case "$pid" in ''|*[!0-9]*) exit 1;; esac
test "$(readlink "/proc/$pid/exe")" = /usr/local/lib/jailbox/jailbox-container
kill -KILL "$pid"
''',
                        check=True, timeout=10,
                    )
                else:
                    # Interrupt the remote foreground process group, as a user
                    # pressing Ctrl-C would. Killing a non-PTY SSH client alone
                    # need not terminate a silent remote command.
                    client.stdin.write(b"\x03")
                    client.stdin.flush()
                try:
                    status = client.wait(timeout=10)
                except subprocess.TimeoutExpired as exc:
                    raise RuntimeError("sandbox push did not exit after interruption") from exc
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


def check_relay(config, container, upstream, pid_file):
    check_relay_push(config, container, upstream, pid_file)
    # Use native Git's ext transport with a fixture that records its own PID
    # then execs the unmodified relay client with the usual arguments.
    ssh = ["ssh", "-T", "-F", config, container]
    subprocess.run(
        ssh + ["umask 077; mkdir /tmp/jailbox-relay-disconnect"],
        check=True, timeout=10,
    )
    try:
        subprocess.run(
            ssh + ["cat > /tmp/jailbox-relay-disconnect/client && chmod 700 /tmp/jailbox-relay-disconnect/client"],
            input=b'''#!/bin/sh
set -eu
printf '%s\\n' "$$" > /tmp/jailbox-relay-disconnect/pid
exec /usr/local/lib/jailbox/jailbox-container dev git origin "$1"
''',
            check=True, timeout=10,
        )
        check_relay_push(config, container, upstream, pid_file, disconnect=True)
    finally:
        subprocess.run(ssh + ["rm -rf /tmp/jailbox-relay-disconnect"], check=True, timeout=10)


if __name__ == "__main__":
    if len(sys.argv) == 5:
        check_relay(sys.argv[1], sys.argv[2], Path(sys.argv[3]), Path(sys.argv[4]))
    else:
        check(sys.argv[1], sys.argv[2], Path(sys.argv[3]))
