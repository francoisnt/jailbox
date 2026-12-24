"""Drive the real coordinator with disposable builds and simulated worker effects."""

import os
from pathlib import Path
import sys
import time
import signal

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from lifecycle import pool, worker, contracts
from lifecycle.processes import append
from traces import trace
from lifecycle.catalog import Fault

mode = os.getenv("POOL_TEST_MODE")


def setup(self, core):
    assert f"owner {os.getpid()} " in self.ledger.read_text()
    (self.log / "fixture").write_text(str(self.fixture))
    self.project.mkdir()
    if mode == "fail":
        sys.exit(42)
    if mode == "wait":
        try:
            self.run(sys.executable, Path(__file__).resolve(), "mutate", self.log)
        finally:
            (self.log / "stopped").touch()


def execute(self, job):
    for key in job.names():
        with self.record(key):
            if isinstance(job, Fault):
                events = trace(job.command, job.policy)
                (self.case / "events").write_text("\n".join(events) + "\n")
                cases = list(job.interruptions(events))
                for name, _, _ in cases:
                    append(self.log / "expected-faults", name)
        if isinstance(job, Fault):
            for name, _, _ in cases:
                with self.record(name):
                    pass


if sys.argv[1:2] == ["mutate"]:
    log = Path(sys.argv[2])
    ledger = Path(os.environ["LIFECYCLE_POOL_LEDGER"])
    assert f"owner {os.getpid()} " in ledger.read_text()
    signal.signal(signal.SIGTERM, signal.SIG_IGN)
    (log / "active").write_text(f"{os.getppid()} {os.getpid()}")
    while True:
        append(log / "writes", "active")
        time.sleep(0.02)
elif Path(sys.argv[0]).name == "worker.py":
    worker.Worker.setup = setup
    worker.Worker.execute = execute
    worker.main(sys.argv[1:])
else:
    pool.WORKER = Path(os.environ["POOL_BUILD"]).parent / "worker.py"
    pool.BUILD = Path(os.environ["POOL_BUILD"])
    if mode == "missing":
        del contracts.CONTRACTS["up"]
    if sys.platform != "linux":
        pool.prepare = lambda cancel, log: cancel.run(
            log,
            [os.environ["WRAPPER_TESTS"], "-test.run", "^TestWrapperProxy$", "--", ROOT / "src"],
        )
    pool.main(sys.argv[1:])
