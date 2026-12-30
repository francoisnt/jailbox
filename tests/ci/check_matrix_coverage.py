#!/usr/bin/env python3
"""Require exactly one successful run per shard and check their combined work."""

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from lifecycle.coverage import check_shards

if __name__ == "__main__":
    count, logs = sys.argv[1:]
    check_shards(count, Path(logs))
    print(
        f"Matrix coverage: {count} shards ran the full matrix; split and focused sweeps are consistent"
    )
