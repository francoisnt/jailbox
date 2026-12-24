#!/usr/bin/env python3
"""Print the newest supported patch or validate the exact release selected by CI."""

import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import go_versions

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument(
        "--github-output",
        action="store_true",
        help="Validate REQUESTED if supplied and append the version to GITHUB_OUTPUT",
    )
    args = parser.parse_args()
    try:
        if args.github_output:
            version = go_versions.resolve(requested=os.environ.get("REQUESTED") or None)
            with open(os.environ["GITHUB_OUTPUT"], "a") as stream:
                print(f"version={version}", file=stream)
        else:
            print(go_versions.resolve())
    except (KeyError, OSError, ValueError) as error:
        sys.exit(f"Error: {error}")
