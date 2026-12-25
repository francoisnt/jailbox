#!/usr/bin/env python3
"""Generate the tested configurations and pinned container images."""

import argparse
from pathlib import Path
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import tested_matrix as matrix

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    modes = parser.add_mutually_exclusive_group()
    for mode in ("write", "check", "outputs"):
        modes.add_argument("--" + mode, action="store_true")
    args = parser.parse_args()
    try:
        if args.outputs:
            print(*matrix.OUTPUTS, sep="\n")
        elif args.write:
            matrix.write()
        elif args.check:
            matrix.check()
        else:
            print(matrix.block(matrix.pins()))
    except (ValueError, OSError) as error:
        sys.exit(f"Error: {error}")
