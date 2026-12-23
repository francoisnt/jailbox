"""Exercise relay interruption with a local, operation-owned Git destination."""

import os
from pathlib import Path
import re
import runpy
import shlex
import signal
import subprocess
import sys
import tempfile
import time

from process_identity import identities_gone, running_identity
from relay_fixture import FIXTURES, FixtureError, write_file
from relay_retained import REF_FORMAT, SNAPSHOT_SCRIPT, host_snapshot, require, same_host


Terminal = runpy.run_path(str(Path(__file__).with_name("shell-terminal.py")))["Terminal"]


def wait_for(fixture, observe, message, timeout=15, pump=None):
    deadline = time.monotonic() + timeout
    while True:
        fixture.check_interruption()
        result = observe()
        if result:
            return result
        if time.monotonic() >= deadline:
            raise FixtureError(message)
        if pump:
            pump()
        else:
            time.sleep(0.05)


def active_transfer(fixture, marker, client, pump=None):
    def observed():
        if client.poll() is not None:
            raise FixtureError("push exited before reaching the blocking receive hook")
        if not marker.exists():
            return None
        fields = marker.read_text().split()
        require(
            len(fields) == 2 and all(field.isdecimal() and int(field) > 1 for field in fields),
            "invalid disposable receive hook process record",
        )
        identities = [(int(pid), running_identity(int(pid))) for pid in fields]
        require(
            len({pid for pid, _ in identities}) == 2 and all(start for _, start in identities),
            "receive hook or its parent exited before interruption",
        )
        fixture.log(f"Active destination process identities: {identities}")
        return identities

    return wait_for(
        fixture, observed, "relay push did not reach the blocking receive hook", pump=pump
    )


def wait_for_host_exit(fixture, identities, pump=None):
    wait_for(
        fixture,
        lambda: identities_gone(identities),
        "host receive hook or receive-pack survived the interruption",
        timeout=10,
        pump=pump,
    )
    fixture.log("Host receive hook and receive-pack exited")


def terminal_cancel(fixture, project, env, marker):
    command = [str(fixture.root / "bin/jailcore"), "shell"]
    output = fixture.root / "relay-terminal"
    fixture.log(f"$ {shlex.join(command)} (PTY, cwd: {project})")
    tty = Terminal(command, project, output, env=env)
    try:
        tty.send(b"unset HISTFILE; printf '__relay_%s__\\n' ready\n")
        wait_for(
            fixture,
            lambda: b"__relay_ready__" in tty.data or tty.process.poll() is not None,
            "public shell did not become ready",
            pump=tty.pump,
        )
        require(
            b"__relay_ready__" in tty.data and tty.process.poll() is None,
            "public shell exited before readiness",
        )
        fixture.log("PTY foreground: git push origin HEAD:refs/heads/cancelled")
        tty.send(b"git push origin HEAD:refs/heads/cancelled\n")
        identities = active_transfer(fixture, marker, tty.process, tty.pump)
        fixture.log("Sending Ctrl-C to the foreground push")
        tty.send(b"\x03")
        wait_for_host_exit(fixture, identities, tty.pump)
        # Interactive Bash may discard the rest of an interrupted command
        # line. Ask for its status at the next prompt rather than chaining it
        # to the push; the marker cannot match an echoed format string.
        tty.send(b"printf '__relay_push_status_%s__\\n' \"$?\"\n")
        match = wait_for(
            fixture,
            lambda: re.search(rb"__relay_push_status_([0-9]+)__", tty.data),
            "foreground push did not return to the shell",
            timeout=10,
            pump=tty.pump,
        )
        status = int(match[1])
        fixture.log(f"Interrupted foreground push exit {status}")
        require(status != 0, "interrupted foreground push reported success")
        tty.send(b"exit 0\n")
        wait_for(
            fixture,
            lambda: tty.process.poll() is not None,
            "public shell did not exit",
            timeout=10,
            pump=tty.pump,
        )
        tty.finish(0)
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            tty.close()
            for suffix in (".stdout", ".stderr"):
                path = output.with_suffix(suffix)
                if path.exists():
                    data = path.read_bytes()
                    fixture.check_auth_output(data)
                    fixture.log(data.decode(errors="replace"))
                    path.unlink()
        except Exception as error:
            if not failed:
                raise
            fixture.log(f"Could not finish PTY cleanup: {error}")


def end_client(client):
    if client.poll() is not None:
        return
    try:
        os.killpg(client.pid, signal.SIGTERM)
    except ProcessLookupError:
        pass
    try:
        client.wait(timeout=5)
    except subprocess.TimeoutExpired:
        try:
            os.killpg(client.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
        client.wait(timeout=5)


def client_disconnect(fixture, project, env, marker):
    command = [
        str(fixture.root / "bin/jailcore"),
        "exec",
        "git",
        "push",
        "ext::/tmp/jailbox-relay-disconnect/client %S",
        "HEAD:refs/heads/disconnected",
    ]
    fixture.log(f"$ {shlex.join(command)} (cwd: {project})")
    with tempfile.TemporaryFile(dir=fixture.root) as output:
        client = subprocess.Popen(
            command,
            cwd=project,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=output,
            stderr=subprocess.STDOUT,
            start_new_session=True,
        )
        try:
            identities = active_transfer(fixture, marker, client)
            fixture.jailbox(
                project,
                "exec",
                "sh",
                "-c",
                (FIXTURES / "disconnect-recorded.sh").read_text(),
                env=env,
                timeout=10,
            )
            wait_for(
                fixture,
                lambda: client.poll() is not None,
                "disconnected push did not exit",
                timeout=10,
            )
            require(client.returncode != 0, "disconnected push reported success")
            wait_for_host_exit(fixture, identities)
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                end_client(client)
                output.seek(0)
                data = output.read()
                fixture.check_auth_output(data)
                fixture.log(data.decode(errors="replace"))
                fixture.log(f"Disconnected push exit {client.returncode}")
            except Exception as error:
                if not failed:
                    raise
                fixture.log(f"Could not finish client cleanup: {error}")


def exercise_cancellation(fixture):
    project = fixture.new_project("cancellation")
    destination = fixture.root / "cancellation.git"
    fixture.git("init", "--bare", "--initial-branch=main", destination)
    hooks = destination / "hooks"
    hooks.mkdir(mode=0o700, exist_ok=True)
    hooks.chmod(0o700)
    hook, marker = hooks / "pre-receive", hooks / "transfer.pid"
    write_file(project / "README", "cancellation fixture\n", 0o644)
    fixture.git("add", "README", cwd=project)
    fixture.git("commit", "-qm", "fixture", cwd=project)
    fixture.git("remote", "add", "origin", destination, cwd=project)
    fixture.git("push", "-u", "origin", "main", cwd=project)
    fixture.register_project(project)
    env = fixture.project_config()

    def sandbox(*args, **kwargs):
        return fixture.jailbox(project, "exec", *args, env=env, **kwargs)

    def refs():
        return fixture.git(
            "--git-dir", destination, "for-each-ref", f"--format={REF_FORMAT}"
        ).stdout

    def state():
        return sandbox("bash", "-euo", "pipefail", "-c", SNAPSHOT_SCRIPT).stdout

    fixture.jailbox(project, "up", env=env, timeout=600)
    sandbox("git", "switch", "-c", "cancellation")
    sandbox(
        "sh",
        "-c",
        "printf new > work && git add work && git -c user.name=Fixture -c user.email=fixture@example.invalid commit -qm cancellation",
    )
    tip = sandbox("git", "rev-parse", "HEAD").stdout.strip()
    sandbox(
        "sh",
        "-c",
        "umask 077; mkdir /tmp/jailbox-relay-disconnect; "
        'printf "%s" "$1" > /tmp/jailbox-relay-disconnect/client; '
        "chmod 700 /tmp/jailbox-relay-disconnect/client",
        "fixture",
        (FIXTURES / "disconnect-client.sh").read_text(),
    )

    def exercise(action, branch):
        host, remote, clone = host_snapshot(fixture, project), refs(), state()
        require(not hook.exists(), "fixture already has a pre-receive hook")
        marker.unlink(missing_ok=True)
        write_file(hook, (FIXTURES / "block-receive.py").read_text(), 0o700)
        try:
            action(fixture, project, env, marker)
            require(refs() == remote, "interrupted transfer changed destination refs")
            same_host(host, host_snapshot(fixture, project))
            require(state() == clone, "interrupted transfer changed sandbox checkout")
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                hook.unlink(missing_ok=True)
            except OSError as error:
                if not failed:
                    raise
                fixture.log(f"Could not remove blocking fixture hook: {error}")
        # Prove the next transfer is a real publication, not merely a fetch
        # of the mirror's cached state, after each interruption independently.
        sandbox("git", "push", "origin", f"HEAD:refs/heads/{branch}")
        require(
            fixture.git(
                "--git-dir", destination, "rev-parse", f"refs/heads/{branch}"
            ).stdout.strip()
            == tip,
            "relay did not publish after interruption",
        )
        sandbox("git", "fetch", "origin")
        same_host(host, host_snapshot(fixture, project))

    fixture.case(
        "foreground relay push cancellation through public shell",
        lambda: exercise(terminal_cancel, "recovered-terminal"),
    )
    fixture.case(
        "relay client disconnect through public exec",
        lambda: exercise(client_disconnect, "recovered-client"),
    )
    fixture.jailbox(project, "stop", env=env)
    fixture.jailbox(project, "--clean", env=env)
