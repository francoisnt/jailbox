#!/usr/bin/env python3
"""Interpose only on this matrix project's reconnection and blocked requests."""

import os
from pathlib import Path
import sys
import time


def record(root, name, *fields):
    with (root / name).open("a", encoding="ascii") as output:
        print(*fields, file=output)


def mode(root, name):
    try:
        return (root / name).read_text().strip()
    except FileNotFoundError:
        return ""


def main():
    tool = Path(sys.argv[0]).name
    args = sys.argv[1:]
    root = Path(os.environ["MATRIX_RECONNECT"])
    if tool == "jailbox-reconnect-command":
        record(root, "effects", args[0], os.getpid())
        if args == ["block"]:
            time.sleep(60)
        return 0
    if tool == "upload-pack":
        if (root / "block-upload").exists():
            record(root, "uploads", os.getpid())
            time.sleep(60)
            return 1
        os.execvp("git", ["git", "upload-pack", *args])
    if tool == "ssh" and args[-1:] == ["/usr/local/lib/jailbox/jailbox-container dev hold"]:
        record(root, "tunnels", os.getpid(), os.getppid(), time.monotonic())
        settings = mode(root, "ssh-mode")
        if settings == "fail":
            print("fixture SSH connection failed", file=sys.stderr)
            return 255
        if settings == "stall":
            time.sleep(60)
            return 255
    if tool == "podman" and len(args) == 3 and args[0] == "container" and len(args[2]) == 64:
        if args[1] == "inspect":
            record(root, "inspections", args[2], os.getpid(), time.monotonic())
        if args[1] in {"inspect", "exists"}:
            settings = mode(root, "engine-mode")
            if settings == "fail":
                return 125
            if settings == "stall":
                time.sleep(60)
                return 125
    real = Path(os.environ["LIFECYCLE_REAL_BIN"]) / tool
    os.execv(real, [tool, *args])


if __name__ == "__main__":
    os.umask(0o077)
    sys.exit(main())
