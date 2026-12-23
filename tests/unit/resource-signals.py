#!/usr/bin/env python3
"""Exercise the core and Podman together in a private terminal process group."""

import os
from pathlib import Path
import signal
import subprocess
import sys
import tempfile
import time

CORE = Path(__file__).resolve().parents[2] / "src/libexec/jailbox-core"
SIGNALS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)


def podman():
    if not os.getppid() == os.getpgrp() == os.getsid(0):
        raise RuntimeError("expected a private session led by the core")
    if sys.argv[1] == "run":
        # Image checks capture the temporary container's output for validation.
        assert sys.argv[2] == "--rm"
    else:
        # No intermediate pipes that a surviving Podman child could hold open.
        for stream, path in ((sys.stdout, "stdout"), (sys.stderr, "stderr")):
            assert os.path.samefile(stream.fileno(), path)
    sig = int(os.environ["TEST_SIGNAL"])
    if sys.argv[1] == "rm":
        assert sys.argv[2:] == ["-f", "dev"]
        assert all(signal.getsignal(s) == signal.SIG_IGN for s in SIGNALS)
    else:
        signal.signal(sig, lambda *_: print("handled"))
    print("engine warning", file=sys.stderr)
    os.killpg(0, sig)
    # Give the core time to react while Podman is still cleaning up.
    time.sleep(0.1)
    print("finished")


def exercise(directory):
    (directory / "podman").symlink_to(Path(__file__).resolve())
    for sig in SIGNALS:
        for operation in (
            ["start-development", "dev"],
            ["image-probe", "dev"],
            ["image-proxy", "proxy", "context"],
            ["rollback-remove", "container", "dev"],
        ):
            rollback = operation[0] == "rollback-remove"
            for s in SIGNALS:
                signal.signal(s, signal.SIG_IGN if rollback else signal.SIG_DFL)
            with (directory / "stdout").open("w") as out, (directory / "stderr").open("w") as err:
                result = subprocess.run(
                    [CORE, "dev", "resource", *operation],
                    env=dict(
                        os.environ,
                        PATH=f"{directory}:{os.environ['PATH']}",
                        TEST_SIGNAL=str(int(sig)),
                    ),
                    start_new_session=True,
                    cwd=directory,
                    stdout=out,
                    stderr=err,
                    timeout=10,
                )
            assert result.returncode == 0, (result, (directory / "stderr").read_text())
            assert (directory / "stdout").read_text() == (
                "finished\n" if rollback else "handled\nfinished\n"
            ), result
            expected = "" if operation[0] == "image-probe" else "engine warning\n"
            assert (directory / "stderr").read_text() == expected, result


if Path(sys.argv[0]).name == "podman":
    podman()
else:
    with tempfile.TemporaryDirectory() as tmp:
        exercise(Path(tmp))
