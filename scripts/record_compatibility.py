#!/usr/bin/env python3
"""Record the tested release."""

import argparse
import os
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import compatibility_branch as branch
from compatibility_history import release_row, TAG
from dependency_updates import read_env
from release_git import ROOT, commit


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("tag")
    tag = parser.parse_args().tag
    if not TAG.fullmatch(tag):
        parser.error(f"Invalid compatibility target '{tag}'; expected vX.Y.Z.")
    tested = commit("HEAD")
    if tested != os.environ["TESTED_COMMIT"]:
        raise ValueError("Checkout does not match the tested commit.")
    branch.record(release_row(tag, tested, read_env(ROOT / "versions.env"), os.environ))


if __name__ == "__main__":
    try:
        main()
    except branch.ERRORS as error:
        sys.exit(f"Error: {error}")
