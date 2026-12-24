#!/usr/bin/env python3
"""Exercise the core and Podman together in a private terminal process group."""

import os
import signal
import sys
import time

SIGNALS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)


def podman():
    if sys.argv[1] == "info":
        print("amd64")
        return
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


podman()
