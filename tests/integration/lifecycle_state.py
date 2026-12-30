#!/usr/bin/env python3
"""Run the full lifecycle matrix or a bounded benchmark."""

import sys
from pathlib import Path

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from lifecycle.pool import main

if __name__ == "__main__":
    main(sys.argv[1:])
