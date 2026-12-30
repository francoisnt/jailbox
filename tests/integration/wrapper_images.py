#!/usr/bin/env python3
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
import wrapper_build
from stages import worker

if __name__ == "__main__":
    sys.exit(worker(wrapper_build.build) if sys.argv[1:2] == ["--worker"] else wrapper_build.main())
