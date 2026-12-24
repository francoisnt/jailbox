"""Substitute both installers while exercising the published editor entry point."""

import os
from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/lib"))


def setup(host, editors):
    print("Setup:", host, editors)
    print("Setup diagnostic", file=sys.stderr)
    sys.exit(int(os.environ["SETUP_STATUS"]))


def apply_updates(values):
    print("Update:", values["CODE_VERSION"])
    if status := int(os.environ["UPDATE_STATUS"]):
        sys.exit(status)
