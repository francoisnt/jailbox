"""Compare creation with full launch on the ledgered Debian headless project."""

from contextlib import contextmanager
import json
import os
import re
from pathlib import Path
import subprocess
import sys
import tempfile
from time import perf_counter

from health_variants import damaged

CORE = Path(__file__).resolve().parents[2] / "src/jailcore"
PROJECT = "/home/jailbox/project"
PROTECTED = "writable-lane/protected"
EXTRA = {
    "socket-mount": "/run/podman/podman.sock",
    "undeclared-overlay": f"{PROJECT}/writable-lane/protected/extra",
    "mask-overlay": f"{PROJECT}/writable-lane/hidden/data",
    "mask-socket": f"{PROJECT}/writable-file",
}
CASES = (
    "rootfs",
    "capabilities",
    "privileges",
    "protected-mount",
    "writable-mount",
    "missing-mask",
    *EXTRA,
)


@contextmanager
def timed(case, phase):
    start = perf_counter()
    yield
    print(f"podman-comparison|{case}|{phase}|{perf_counter() - start:.6f}", flush=True)


def inspect(name):
    data = subprocess.check_output(["podman", "container", "inspect", name])
    (container,) = json.loads(data)
    return container


def defects(container):
    """Independent expectations for the fixture, including mask intent only."""
    host = container["HostConfig"]
    if host["ReadonlyRootfs"] is not True:
        yield "rootfs"
    if container["BoundingCaps"] or container["EffectiveCaps"]:
        yield "capabilities"
    if not any(
        opt in ("no-new-privileges", "no-new-privileges=true") for opt in host["SecurityOpt"] or []
    ):
        yield "privileges"
    mounts = container["Mounts"]
    for case, path, writable in (
        ("protected-mount", "writable-lane/protected", False),
        ("writable-mount", "writable-lane", True),
    ):
        matches = [m for m in mounts if m["Destination"] == f"{PROJECT}/{path}"]
        if len(matches) != 1 or matches[0]["RW"] is not writable:
            yield case
    for case, destination in EXTRA.items():
        if any(m["Destination"] == destination for m in mounts):
            yield case
    argv = container["Config"]["CreateCommand"]
    masks = [
        arg[5:].split(":")
        for prev, arg in zip(argv, argv[1:])
        if prev == "--security-opt" and arg.startswith("mask=")
    ]
    if len(masks) != 1 or sorted(masks[0]) != [
        f"{PROJECT}/writable-file",
        f"{PROJECT}/writable-lane/hidden",
    ]:
        yield "missing-mask"


def check(container, case):
    expected = [] if case == "healthy" else [case]
    actual = list(defects(container))
    if actual != expected:
        raise AssertionError(f"{case}: expected {expected}, inspection found {actual}")


def probe(name, args, case):
    # The stage ledger also covers interruption or partial creation. Remove
    # only the ID returned by this create, never a failed name collision.
    with timed(case, "create"):
        cid = subprocess.check_output(["podman", "create", *args], text=True).strip()
        if not re.fullmatch("[a-f0-9]{64}", cid):
            raise AssertionError("invalid probe ID")
    try:
        with timed(case, "inspect"):
            container = inspect(cid)
            if container["Name"] != name or container["State"]["Running"] is not False:
                raise AssertionError("expected an unstarted probe")
            check(container, case)
    finally:
        with timed(case, "cleanup"):
            subprocess.run(["podman", "rm", cid], check=True)


def compare(name, probe_name, directory):
    project = Path.cwd()
    with timed("healthy", "setup"):
        for path in ("writable-lane", PROTECTED, "writable-lane/hidden"):
            (project / path).mkdir()
            (project / path).chmod(0o755)
        for path in ("writable-file", "writable-lane/hidden/data"):
            (project / path).write_text("private")
            (project / path).chmod(0o644)
        (project / ".git/info").mkdir(exist_ok=True)
        with (project / ".git/info/exclude").open("a") as exclude:
            exclude.write("\n/writable-file\n/writable-lane/hidden/\n")
        env = {k: v for k, v in os.environ.items() if not k.startswith("JAILBOX_CONFIG_")}
        env.update(
            JAILBOX_CONFIG_DEV_IMAGE="jailbox-test-debian",
            JAILBOX_CONFIG_GIT_RELAY="off",
            JAILBOX_CONFIG_EGRESS_ALLOW="",
            JAILBOX_CONFIG_EPHEMERAL_HOME="false",
            JAILBOX_CONFIG_WRITABLE_PATHS_0="writable-lane",
            JAILBOX_CONFIG_READONLY_PATHS_0=PROTECTED,
            JAILBOX_CONFIG_HIDDEN_PATHS_0="writable-lane/hidden",
            JAILBOX_CONFIG_HIDDEN_PATHS_1="writable-file",
        )
    with timed("healthy", "up"):
        subprocess.run([CORE, "up"], env=env, check=True)
    with timed("healthy", "inspect-running"):
        live = inspect(name)
        check(live, "healthy")
        command = live["Config"]["CreateCommand"]
        if Path(command[0]).name != "podman" or command[1:3] != ["run", "-d"]:
            raise AssertionError("unexpected production run command")
        args = command[3:]
        identity = args.index("--name") + 1
        if args[identity] != name or name == probe_name or not live["State"]["Running"]:
            raise AssertionError("unexpected production container identity")
        args[identity] = probe_name
        receipt = directory / "probe-id"
        args[args.index("--cidfile") + 1] = str(receipt)
    for case in ("healthy", *CASES):
        changed = args
        if case != "healthy":
            changed = damaged(args, case, project, directory / "socket-source", PROTECTED)
        receipt.unlink(missing_ok=True)
        probe(probe_name, changed, case)
    with timed("healthy", "verify-cleanup"):
        if subprocess.run(["podman", "container", "exists", probe_name]).returncode != 1:
            raise AssertionError("could not confirm probe cleanup")
    with timed("healthy", "reuse"):
        subprocess.run([CORE, "up"], env=env, check=True)
        if inspect(name)["Id"] != live["Id"]:
            raise AssertionError("inspection changed the running container")
    with timed("healthy", "stop"):
        subprocess.run([CORE, "stop"], env=env, check=True)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as scratch:
        compare(sys.argv[1], sys.argv[2], Path(scratch))
