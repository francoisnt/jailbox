"""Discover shell sources once for ShellCheck, portable syntax and packaging."""

import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
CONTAINER = Path("src/container")
LAUNCHER = Path("src/jailbox")
INSTALLER = Path("src/install.sh")
SHELLS = {
    f"#!{prefix}{shell}".encode(): shell
    for prefix in ("/bin/", "/usr/bin/env ")
    for shell in ("sh", "bash")
}


def fail(error):
    raise error


def sources(*folders):
    yield LAUNCHER
    yield INSTALLER
    for folder in ("src/host", CONTAINER, "scripts", *folders):
        for base, dirs, names in os.walk(ROOT / folder, onerror=fail):
            dirs[:] = sorted(d for d in dirs if d != "__pycache__")
            for name in sorted(names):
                path = Path(base) / name
                if not path.is_symlink() and path.is_file():
                    yield path.relative_to(ROOT)


def interpreter(path):
    container = CONTAINER in path.parents
    required = path in (LAUNCHER, INSTALLER)
    if not (
        container
        or required
        or path.parts[0] in ("scripts", "tests")
        or Path("src/host") in path.parents
    ):
        return None
    if path.name.endswith(".env") or path.name.startswith(".env."):
        return None
    file = ROOT / path
    if file.is_symlink() or not file.is_file():
        raise ValueError(f"cannot lint changed shell candidate: {path}")
    with file.open("rb") as stream:
        first = stream.readline(128).rstrip(b"\n")
    if first in SHELLS:
        return SHELLS[first]
    if container and (path.suffix == ".sh" or CONTAINER / "runtime/bin" in path.parents):
        raise ValueError(f"unsupported shell shebang in {path}")
    if required or path.suffix == ".sh":
        return "bash"


def check(*folders):
    for path in sources(*folders):
        if shell := interpreter(path):
            try:
                subprocess.run([shell, "-n", path], cwd=ROOT, check=True)
            except subprocess.CalledProcessError as error:
                if CONTAINER in path.parents:
                    raise ValueError(f"invalid container shell source: {path}") from error
                raise
    if sys.platform == "darwin":
        subprocess.run(["/bin/bash", "-n", INSTALLER], cwd=ROOT, check=True)
