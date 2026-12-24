"""Parse the shell programs with their supported interpreters."""

import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]


def fail(error):
    raise error


def check(*folders):
    for path in ("src/install.sh", "src/jailbox"):
        subprocess.run(["bash", "-n", path], cwd=ROOT, check=True)
    if sys.platform == "darwin":
        subprocess.run(["/bin/bash", "-n", "src/install.sh"], cwd=ROOT, check=True)
    for folder in ("src/host", "scripts", *folders):
        for base, _, names in os.walk(ROOT / folder, onerror=fail):
            for name in sorted(names):
                path = Path(base) / name
                if name.endswith(".sh") and not path.is_symlink():
                    subprocess.run(["bash", "-n", path.relative_to(ROOT)], cwd=ROOT, check=True)
    # Lint owns the shared container shell discovery until 11.5.1.7.
    result = subprocess.run(
        ["bash", "-c", "source scripts/lib/container-shells.sh && check_container_syntax src"],
        cwd=ROOT,
    )
    if result.returncode:
        raise ValueError("invalid container shell source")
