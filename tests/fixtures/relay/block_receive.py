#!/usr/bin/env python3
"""Hold a disposable receive-pack before it can update refs."""

import os
from pathlib import Path
import time


def main():
    marker = Path(__file__).with_name("transfer.pid")
    pending = marker.with_suffix(".pending")
    with pending.open("x", encoding="ascii") as stream:
        os.fchmod(stream.fileno(), 0o600)
        stream.write(f"{os.getpid()} {os.getppid()}\n")
    pending.replace(marker)
    # A broken cancellation must never publish a ref or hang forever.
    time.sleep(60)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
