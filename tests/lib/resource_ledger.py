"""Exact Podman names registered before mutation, retained until confirmed absent."""

import fcntl
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

from process_identity import running_identity
from project_identity import prefix

REMOVE = {
    "container": ("rm",),
    "volume": ("volume", "rm"),
    "network": ("network", "rm"),
    "image": ("rmi",),
}


def project_resources(project):
    path = Path(project)
    if ".." in path.parts or not re.match(r"^/(private/)?tmp/jailbox-(editor|e2e)-", str(path)):
        raise ValueError(f"refusing to record resources for non-fixture project {project}")
    name = prefix(path)
    return [
        ("container", name),
        ("container", name + "-proxy"),
        ("volume", name + "-home"),
        ("network", name + "-net"),
        ("network", name + "-net-internal"),
        ("network", name + "-net-external"),
        ("image", name + "-proxy"),
        ("image", name + "-image"),
        ("image", name + "-dev"),
    ]


def boot_id():
    try:
        if sys.platform == "linux":
            value = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
            return value if len(value.split()) == 1 else None
        return "_".join(
            subprocess.check_output(["sysctl", "-n", "kern.boottime"], text=True).split()
        )
    except (OSError, subprocess.CalledProcessError, UnicodeError):
        return None


def identity(pid):
    """None proves exit. Observation errors must never count as exit."""
    if sys.platform == "linux":
        return running_identity(pid)
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return None
    start = subprocess.check_output(["ps", "-o", "lstart=", "-p", str(pid)], text=True)
    return "_".join(start.split())


def append(path, data):
    # No O_CREAT. A launcher whose ledger disappeared must fail before exec.
    fd = os.open(path, os.O_WRONLY | os.O_APPEND)
    try:
        if os.write(fd, data) != len(data):
            raise OSError("incomplete ledger record")
    finally:
        os.close(fd)


def validate(kind, name):
    if kind not in REMOVE or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]*", name):
        raise ValueError(f"invalid resource {kind} {name!r}")


def record(path, resources):
    lines = []
    for kind, name in resources:
        validate(kind, name)
        lines.append(f"{kind} {name}\n")
    append(path, "".join(lines).encode())


def register(path, pid=None):
    pid = pid or os.getpid()
    start = identity(pid)
    if not start:
        raise OSError("missing ledger owner identity")
    append(path, f"owner {pid} {start}\n".encode())


def registration(path):
    """For single-threaded launchers only. Register the child before exec."""
    parent = os.getpid()

    def before_exec():
        register(path)
        if os.getppid() != parent:
            raise OSError("launcher exited during registration")

    return before_exec


def ended(lines, *, runner=None):
    header, pid, start, boot = lines[0].split()
    if header != "run" or (runner is not None and pid != str(runner)):
        return False
    owners = [] if runner is not None else [(pid, start)]
    for line in lines[1:]:
        if line.split()[:1] == ["owner"]:
            _, worker, token = line.split()
            owners.append((worker, token))
    if not owners:
        return True
    current = boot_id()
    if not current or boot == "unknown" or not identity(os.getpid()):
        return False
    for pid, start in owners:
        if not re.fullmatch("[1-9][0-9]*", pid) or start == "unknown":
            return False
        if boot == current:
            if sys.platform == "linux" and not re.fullmatch("[0-9]+", start):
                return False
            observed = identity(int(pid))
            if observed == start or observed == "":
                return False
    return True


def podman(lock, *args):
    return subprocess.run(
        ["podman", *args],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        pass_fds=(lock.fileno(),),
    ).returncode


def sweep(path, *, runner=None, label="stale test"):
    # Keep the lock inode permanently. A surviving Podman command inherits
    # the lock even if its coordinator dies during removal.
    with (path.parent / ".cleanup.lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print(
                f"Could not lock cleanup for {path.name}, leaving it for a later retry",
                file=sys.stderr,
            )
            return
        data = path.read_text()
        lines = data.splitlines()
        if not data.endswith("\n") or not ended(lines, runner=runner):
            if runner is not None:
                raise AssertionError(
                    "a resource owner is still active or uncertain, preserving its resources and ledger"
                )
            return
        # A dying runner could have registered a child after the first read.
        # An unregistered orphan cannot pass registration's parent check.
        if path.read_text() != data:
            return
        entries = {}
        for line in lines[1:]:
            if line.split()[:1] == ["owner"]:
                continue
            kind, name = line.split()
            validate(kind, name)
            entries[kind, name] = None

        for kind, command in REMOVE.items():
            for resource, name in entries:
                if resource == kind and podman(lock, kind, "exists", name) == 0:
                    print(f"  Removing {label} {kind} {name}", flush=True)
                    podman(lock, *command, "-f", name)
        remaining = [
            (kind, name) for kind, name in entries if podman(lock, kind, "exists", name) != 1
        ]
        if not remaining:
            path.unlink()
            return
        print(
            f"  Keeping {len(remaining)} {label} ledger entries for a later retry", file=sys.stderr
        )
        with tempfile.TemporaryDirectory(dir=path.parent) as directory:
            tmp = Path(directory) / path.name
            tmp.write_text(lines[0] + "\n")
            record(tmp, remaining)
            tmp.replace(path)


def prune(directory, skip=None):
    for path in directory.glob("*.ledger"):
        if path == skip or path.is_symlink() or not path.is_file():
            continue
        try:
            sweep(path)
        except (
            OSError,
            ValueError,
            IndexError,
            OverflowError,
            subprocess.CalledProcessError,
        ) as exc:
            print(f"Preserving {path.name}: {exc}", file=sys.stderr)


def begin(tag, pid=None):
    state = Path(os.environ.get("XDG_STATE_HOME") or Path.home() / ".local/state")
    directory = Path(
        os.environ.get("JAILBOX_TEST_LEDGER_DIR") or state / "jailbox-test-ledger"
    ).absolute()
    directory.mkdir(parents=True, exist_ok=True)
    pid = pid or os.getpid()
    with tempfile.NamedTemporaryFile(
        dir=directory, prefix=tag + "-", suffix=".ledger", delete=False, mode="w"
    ) as stream:
        print("run", pid, identity(pid) or "unknown", boot_id() or "unknown", file=stream)
    path = Path(stream.name)
    prune(directory, path)
    return path
