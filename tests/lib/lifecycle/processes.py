"""Worker-owned processes, FIFO interruption and permanent command evidence."""

from contextlib import contextmanager, nullcontext
import os
import select
import shlex
import shutil
import signal
import subprocess
import sys
import time

from process_identity import running_identity
from runner_log import timestamp
from workers import Cancellation, signal_group


def append(path, line):
    with path.open("a") as stream:
        print(line, file=stream)


def require(ok, message):
    if not ok:
        raise AssertionError(message)


def registration(ledger):
    parent = os.getpid()

    def register():
        record_owner(ledger)
        require(os.getppid() == parent, "launcher exited during registration")

    return register


def record_owner(ledger):
    # Single-threaded launchers call this before exec. Even if the parent dies,
    # no child can start mutating before it is visible to stale-run cleanup.
    pid = os.getpid()
    if sys.platform == "linux":
        start = running_identity(pid)
    else:
        start = "_".join(
            subprocess.check_output(["ps", "-o", "lstart=", "-p", str(pid)], text=True).split()
        )
    require(start, "missing ledger owner identity")
    record = f"owner {pid} {start}\n".encode()
    fd = os.open(ledger, os.O_WRONLY | os.O_APPEND)
    try:
        require(os.write(fd, record) == len(record), "incomplete owner record")
    finally:
        os.close(fd)


BARRIER_TIMEOUT = 60


class Commands:
    def __init__(self, fixture, log, ledger):
        self.fixture = fixture
        self.project = fixture / "project"
        self.log = log
        self.ledger = ledger
        self.cli = fixture / "runtime/jailcore"
        self.env = {
            k: v
            for k, v in os.environ.items()
            if not k.startswith(("JAILBOX_CONFIG_", "LIFECYCLE_"))
        }
        self.env["LIFECYCLE_POOL_LEDGER"] = str(ledger)
        self.case = log
        self.cancel = Cancellation()
        self.sequence = 0

    def start(self, args, *, stop=signal.SIGKILL, **options):
        # A paused core or one rolling back may ignore further signals.
        return self.cancel.start(
            args,
            stop=stop,
            cwd=self.project,
            env=self.env,
            preexec_fn=registration(self.ledger),
            **options,
        )

    def run(self, *args, check=True, input=None, merge=False, stop=signal.SIGKILL):
        with self.start(
            args,
            stop=stop,
            stdin=subprocess.PIPE if input is not None else subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT if merge else subprocess.PIPE,
        ) as child:
            stdout, stderr = child.communicate(input)
            result = subprocess.CompletedProcess(args, child.returncode, stdout, stderr)
        if check and result.returncode:
            print((stderr or stdout).decode(errors="replace"), file=sys.stderr)
            result.check_returncode()
        return result

    @contextmanager
    def settings(self, **changes):
        previous = self.env
        self.env = dict(previous, **{k: str(v) for k, v in changes.items()})
        try:
            yield
        finally:
            self.env = previous

    @contextmanager
    def barrier(self):
        ready = self.fixture / "ready"
        release = self.fixture / "release"
        for path in (ready, release):
            path.unlink(missing_ok=True)
            os.mkfifo(path, 0o600)
        with (
            self.settings(LIFECYCLE_READY=ready, LIFECYCLE_RELEASE=release),
            os.fdopen(os.open(ready, os.O_RDWR | os.O_NONBLOCK), "rb", buffering=0) as pipe,
        ):
            yield pipe

    def capture(self, *args, barrier=False):
        self.sequence += 1
        target = self.case / f"command.{self.sequence:04d}"
        index = self.log / "command-index.tsv"
        relative = target.relative_to(self.log)
        append(index, f"{relative}\t{shlex.join(map(str, args))}")
        child = None
        try:
            with (
                target.open("wb") as stream,
                self.barrier() if barrier else nullcontext() as ready,
                self.start(
                    args, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT
                ) as child,
                child.stdout,
            ):
                output = stream_output(child, stream, ready)
                status = child.wait()
                if barrier:
                    require(status == -signal.SIGKILL, "command escaped interruption")
        finally:
            if child is not None:
                status = child.returncode
                if status < 0:
                    status = 128 - status
                append(index, f"{relative}\texit={status}")
            else:
                append(index, f"{relative}\tlaunch failed")
            if target.exists():
                shutil.copyfile(target, self.case / "command")
        return subprocess.CompletedProcess(args, status, output.decode(errors="replace"))

    def expect(self, command, success=True):
        result = self.capture(self.cli, command)
        require(
            (result.returncode == 0) == success,
            f"{command} exited {result.returncode}: {result.stdout}",
        )
        return result

    def podman(self, *args):
        return self.run("podman", *args).stdout.decode().rstrip("\n")

    def git(self, *args):
        return self.run("git", *args).stdout.decode().rstrip("\n")

    def ssh(self, *args, check=True):
        return self.run("ssh", "-F", self.generation / "ssh_config", *args, check=check)

    def exists(self, kind, name):
        result = self.run("podman", kind, "exists", name, check=False)
        require(
            result.returncode in (0, 1),
            f"could not inspect {kind} {name} (exit {result.returncode}): {result.stderr!r}",
        )
        return not result.returncode

    def present(self, kind, *names):
        for name in names:
            require(self.exists(kind, name), f"missing {kind} {name}")

    def absent(self, kind, *names):
        for name in names:
            require(not self.exists(kind, name), f"unexpected surviving {kind} {name}")


def stream_output(child, log, ready):
    """Drain the pipe even on barrier failure, including a final partial line."""
    output = bytearray()
    offset = 0
    deadline = time.monotonic() + BARRIER_TIMEOUT
    token = b""
    error = None
    readers = [child.stdout]
    if ready:
        readers.append(ready)
    while readers:
        if ready in readers:
            if child.poll() is not None:
                error = "mutation barrier was not reached"
            elif time.monotonic() >= deadline:
                error = "mutation barrier timed out"
            if error:
                signal_group(child, signal.SIGKILL)
                readers.remove(ready)
                continue
        for source in select.select(readers, [], [], 0.1 if ready in readers else None)[0]:
            chunk = os.read(source.fileno(), 65536)
            if source is ready:
                token += chunk
                if b"\n" in token or len(token) >= 6:
                    if token != b"ready\n":
                        error = "invalid barrier notification"
                    signal_group(child, signal.SIGKILL)
                    readers.remove(ready)
            elif chunk:
                output.extend(chunk)
                while (end := output.find(b"\n", offset)) >= 0:
                    log.write(timestamp(output[offset:end]) + b"\n")
                    offset = end + 1
                log.flush()
            else:
                readers.remove(source)
    if offset < len(output):
        log.write(timestamp(output[offset:]) + b"\n")
    if error:
        raise AssertionError(error)
    return output
