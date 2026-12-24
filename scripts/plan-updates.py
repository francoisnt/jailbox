#!/usr/bin/env python3
"""List available updates or verify release pins."""

import argparse
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/lib"))
from dependency_sources import available_updates, codium_commit, plan_updates
from dependency_updates import codium_pin, update_lines


def check_release():
    try:
        updates, pins = available_updates()
    except (OSError, ValueError):
        print("Could not verify that all dependency pins are current.", file=sys.stderr)
        raise
    if updates:
        print("Release requires updated dependency pins. Available updates:", file=sys.stderr)
        print(*update_lines(updates), sep="\n", file=sys.stderr)
        sys.exit("Run python3 scripts/plan-updates.py locally for the full update values.")
    version, pinned = codium_pin(pins)
    try:
        commit = codium_commit(version)
    except ValueError as error:
        raise ValueError(
            f"Could not verify the VSCodium build commit for {version}.\n{error}"
        ) from error
    if pinned != commit:
        raise ValueError(
            f"CODIUM_COMMIT does not match VSCodium {version}. To update it, run:\n"
            f"  python3 scripts/apply-updates.py CODIUM_VERSION={version} CODIUM_COMMIT={commit}"
        )
    print("All dependency pins are current.", file=sys.stderr)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    parser.add_argument("--check", action="store_true")
    try:
        if parser.parse_args().check:
            check_release()
        else:
            for line in update_lines(plan_updates()):
                print(line)
    except (OSError, ValueError) as error:
        sys.exit(f"Error: {error}")
