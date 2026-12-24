#!/usr/bin/env python3
"""Apply one or more lines of KEY=VALUE pairs from plan-updates.py."""

from pathlib import Path
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
from apply_updates import apply_updates
from dependency_updates import parse_update

if __name__ == "__main__":
    if not sys.argv[1:]:
        print("usage: apply-updates.py UPDATE...", file=sys.stderr)
        sys.exit(2)
    try:
        values = parse_update(" ".join(sys.argv[1:]))
    except ValueError as error:
        print(f"Error: {error}", file=sys.stderr)
        sys.exit(2)
    try:
        apply_updates(values)
    except (ValueError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
