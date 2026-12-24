"""Exercise the real pool on an isolated suite tree without running builds."""

import os
from pathlib import Path
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from portable import catalog, suite_pool
from runner_log import Log, Results
from workers import Cancellation

tree = Path(sys.argv[1])
tests = tree / "tests"
cancellation = Cancellation()
cancellation.install()
results = Results("portable", Log())
suite_pool(
    tests,
    catalog(tests, "portable"),
    tree / "run",
    int(sys.argv[2]),
    results,
    cancellation,
    os.environ,
)
sys.exit(int(bool(results.failed)))
