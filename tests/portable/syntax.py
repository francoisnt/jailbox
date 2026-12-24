"""Parse the shell programs with their supported interpreters."""

import os
from pathlib import Path
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]


def fail(error):
    raise error


def check():
    for path in ("src/jailbox", "src/install.sh"):
        subprocess.run(["bash", "-n", path], cwd=ROOT, check=True)
    if sys.platform == "darwin":
        subprocess.run(["/bin/bash", "-n", "src/install.sh"], cwd=ROOT, check=True)
    for folder in ("src/host", "scripts", "tests"):
        for base, _, names in os.walk(ROOT / folder, onerror=fail):
            for name in sorted(names):
                path = Path(base) / name
                if name.endswith(".sh") and not path.is_symlink():
                    subprocess.run(["bash", "-n", path.relative_to(ROOT)], cwd=ROOT, check=True)
    # Shared with lint and packaging until shell discovery moves in 11.5.1.7.
    subprocess.run(
        ["bash", "-c", "source scripts/lib/container-shells.sh && check_container_syntax src"],
        cwd=ROOT,
        check=True,
    )


if __name__ == "__main__":
    check()
