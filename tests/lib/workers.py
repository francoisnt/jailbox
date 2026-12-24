"""Run foreground commands and bounded groups of supervised workers."""

from collections import deque
import os
import signal
import subprocess
import time


class Cancelled(SystemExit):
    """The coordinator was interrupted by a signal."""


class Cancellation:
    """Record signals even during launch. Join children before returning the status."""

    def __init__(self):
        self.signum = 0
        self.foreground = None

    def install(self):
        for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
            signal.signal(sig, self.interrupt)

    def interrupt(self, signum, _frame):
        if not self.signum:
            self.signum = signum
            self.forward()

    def forward(self):
        if self.foreground:
            try:
                os.killpg(self.foreground.pid, self.signum)
            except ProcessLookupError:
                pass

    def check(self):
        if self.signum:
            raise Cancelled(128 + self.signum)

    def run(self, log, command, **options):
        self.check()
        child = subprocess.Popen(
            command,
            start_new_session=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            **options,
        )
        self.foreground = child
        try:
            if self.signum:
                self.forward()
            with child.stdout:
                for line in child.stdout:
                    log.line(line.removesuffix(b"\n"))
            status = child.wait()
        finally:
            if child.poll() is None:
                try:
                    os.killpg(child.pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
                child.wait()
            self.foreground = None
        self.check()
        if status:
            raise subprocess.CalledProcessError(status, command)


def run_workers(jobs, limit, launch, report, progress, cancellation):
    """Stop scheduling on failure, drain active jobs, and cancel on interruption."""
    if limit < 1:
        raise ValueError("worker limit must be positive")
    pending = deque(jobs)
    active = {}
    failed = False
    try:
        while active or (pending and not failed):
            cancellation.check()
            for child, (job, start) in list(active.items()):
                status = child.poll()
                if status is None:
                    continue
                del active[child]
                if status:
                    failed = True
                report(job, status if status >= 0 else 128 - status, int(time.monotonic() - start))
            while pending and not failed and len(active) < limit:
                job = pending.popleft()
                cancellation.check()
                start = time.monotonic()
                active[launch(job)] = (job, start)
            progress(len(active))
            if active:
                time.sleep(0.05)
    finally:
        for child in active:
            child.terminate()
        for child in active:
            child.wait()
    cancellation.check()
