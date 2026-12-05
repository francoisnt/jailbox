#!/usr/bin/env python3
"""Use the runner's Podman storage without exposing its HOME to Git or jailbox."""

import json
import os
import sys
from pathlib import Path


def main():
    settings = json.loads(Path(__file__).with_name("podman-settings.json").read_text())
    executable = settings["executable"]
    os.execve(executable, [executable, "--remote=false", *sys.argv[1:]], settings["environment"])


if __name__ == "__main__":
    main()
