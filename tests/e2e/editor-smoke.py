#!/usr/bin/env python3
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from editor import smoke
from stages import worker

if __name__ == "__main__":
    sys.exit(worker(smoke.exercise) if sys.argv[1:2] == ["--worker"] else smoke.main())
