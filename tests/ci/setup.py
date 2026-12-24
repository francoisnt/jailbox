#!/usr/bin/env python3
"""Install portable tools, Linux CI prerequisites or local macOS dependencies."""

import argparse
import os
import subprocess
import sys

from host_setup import ROOT, setup
from apply_updates import apply_updates
from dependency_updates import parse_update

if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("host", choices=("portable", "linux", "macos"))
    parser.add_argument("--with-editors", nargs="*", metavar="UPDATE")
    args = parser.parse_args()
    if args.host == "portable" and args.with_editors is not None:
        parser.error("portable setup does not install editors")
    os.chdir(ROOT)
    if args.with_editors:
        if args.host != "linux":
            parser.error("only Linux installs pinned editors")
        try:
            values = parse_update(" ".join(args.with_editors))
        except ValueError as error:
            parser.error(str(error))
    try:
        if args.with_editors:
            apply_updates(values)
        setup(args.host, args.with_editors is not None)
    except subprocess.CalledProcessError as error:
        sys.exit(error.returncode)
    except (OSError, ValueError) as error:
        sys.exit(f"Error: {error}")
