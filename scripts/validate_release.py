#!/usr/bin/env python3
"""Validate local release assets before tagging or publication."""

import argparse
from pathlib import Path
import signal
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
from release_bundle import PACKAGE_ERRORS, validate

if __name__ == "__main__":
    # Unwind temporary directories when a build is cancelled.
    signal.signal(signal.SIGTERM, lambda signum, frame: sys.exit(128 + signum))
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version")
    parser.add_argument("dist", type=Path)
    args = parser.parse_args()
    try:
        validate(args.version, args.dist)
    except PACKAGE_ERRORS as error:
        sys.exit(f"Error: {error}")
