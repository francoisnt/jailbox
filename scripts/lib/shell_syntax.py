"""Discover shell sources once for ShellCheck, portable syntax and packaging."""

import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]
INSTALLER = Path("src/install.sh")
BUILT = ROOT / "src/libexec"
SHELLS = {
    f"#!{prefix}{shell}".encode(): shell
    for prefix in ("/bin/", "/usr/bin/env ")
    for shell in ("sh", "bash")
}


def fail(error):
    raise error


def sources(*folders):
    for folder in ("src", "scripts", *folders):
        for base, dirs, names in os.walk(ROOT / folder, onerror=fail):
            dirs[:] = sorted(d for d in dirs if d != "__pycache__" and Path(base) / d != BUILT)
            for name in sorted(names):
                yield (Path(base) / name).relative_to(ROOT)


def interpreter(path):
    file = ROOT / path
    if path.name.endswith(".env") or path.name.startswith(".env."):
        return None
    if file.is_symlink() or not file.is_file():
        return None
    with file.open("rb") as stream:
        first = stream.readline(128).rstrip(b"\n")
    return SHELLS.get(first) or ("bash" if path.suffix == ".sh" else None)


def check(*folders):
    for path in sources(*folders):
        if shell := interpreter(path):
            subprocess.run([shell, "-n", path], cwd=ROOT, check=True)
    if sys.platform == "darwin":
        subprocess.run(["/bin/bash", "-n", INSTALLER], cwd=ROOT, check=True)
