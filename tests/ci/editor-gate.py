#!/usr/bin/env python3
"""Stable entry point used from the release tag by the daily editor workflow."""

from pathlib import Path
import os
import sys

from ci_step import ROOT, capture

if __name__ == "__main__":
    if sys.argv[1:2] == ["setup"]:
        setup = Path(__file__).with_name("setup.py")
        capture(
            "editor",
            "setup",
            [sys.executable, "-u", setup, "linux", "--with-editors", *sys.argv[2:]],
        )
    elif sys.argv[1:] == ["test"]:
        runner = ROOT / "tests/run"
        os.execl(runner, runner, "editor")
    else:
        print("usage: editor-gate.py setup [UPDATE...] | test", file=sys.stderr)
        sys.exit(2)
