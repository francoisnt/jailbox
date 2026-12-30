#!/usr/bin/env python3
"""Check formatting and vet the native Go module."""

import os
from pathlib import Path
import subprocess
import sys


def check():
    source = Path(__file__).resolve().parents[1]
    env = dict(os.environ, CGO_ENABLED="0", GOTOOLCHAIN="local", GOWORK="off")
    paths = subprocess.check_output(
        ["gofmt", "-l", "cmd", "internal"], cwd=source, env=env, text=True
    )
    if paths:
        raise ValueError(
            "Run gofmt on these files:\n" + "\n".join(f"  {name}" for name in paths.splitlines())
        )
    subprocess.run(["go", "vet", "-mod=readonly", "./..."], cwd=source, env=env, check=True)


if __name__ == "__main__":
    try:
        check()
    except subprocess.CalledProcessError as error:
        sys.exit(error.returncode)
    except (OSError, ValueError) as error:
        sys.exit(str(error))
