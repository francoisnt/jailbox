from pathlib import Path
import os
import sys
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import stages
import resource_ledger


def wait_for_release(path):
    # Keep the loop in a separate frame. In CPython 3.13 a signal at the
    # backward jump can bypass a finally block surrounding the loop itself.
    while not path.exists():
        time.sleep(0.05)


def fixture(stage):
    root, name = stage.logs, stage.name
    with stage.phase("fixture"):
        try:
            assert os.environ["JAILBOX_TEST_PROGRESS_TERMINAL"] == "false"
            if stage.ledger:
                assert f"owner {os.getpid()} " in stage.ledger.read_text()
            (root / f"{name}.started").touch()
            wait_for_release(root / f"{name}.release")
            if name == "crash":
                raise RuntimeError("intentional crash")
            stage.passed = 2 if name == "failed-exit" else 1
            if name == "failed-exit":
                sys.exit(42)
            if name == "assertion":
                stage.failed = 1
        finally:
            time.sleep(0.05)
            if not (root / "dependency").exists():
                (root / "dependency-lost").touch()
            print("fixture cleanup finished")
            (root / f"{name}.cleaned").touch()
            if name == "cleanup-failure":
                sys.exit(23)


class Pool(stages.Pool):
    def launch(self, name):
        if os.getenv("STAGE_TEST_LAUNCH_FAILURE") == "1":
            raise OSError("intentional launch failure")
        child = super().launch(name)
        sig = int(os.getenv("STAGE_TEST_REGISTRATION_SIGNAL", 0))
        if sig:
            while not (self.logs / f"{name}.started").exists() and child.poll() is None:
                time.sleep(0.01)
            os.kill(os.getpid(), sig)
        return child


def main():
    if sys.argv[1] == "--worker":
        status = stages.worker(fixture)
        path = Path(sys.argv[3]) / f"{sys.argv[2]}.counts"
        if sys.argv[2] == "missing-counts":
            path.unlink()
        elif sys.argv[2] == "bad-counts":
            path.write_text("invalid nope\n")
        return status
    root = Path(sys.argv[1])
    path = None
    if os.getenv("STAGE_TEST_LEDGER") == "1":
        os.environ["JAILBOX_TEST_LEDGER_DIR"] = str(root / "ledger")
        path = resource_ledger.begin("fixture")
    pool = Pool(
        "runtime",
        "fixture/explicit",
        root,
        sys.argv[2:],
        limit=int(os.environ["STAGE_TEST_WORKERS"]),
        path=path,
    )
    dependency = root / "dependency"
    dependency.touch()
    status = 1
    try:
        status = pool.run()
        (root / "totals").write_text(f"{pool.passed} {pool.failed}\n")
        (root / "failed-stages").write_text("\n".join(pool.failures))
    except SystemExit as exc:
        status = exc.code
    finally:
        dependency.unlink()
        (root / "parent.cleaned").write_text(str(status))
    return status


sys.exit(main())
