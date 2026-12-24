"""Run foreground commands and bounded groups of supervised workers."""

from collections import deque
from contextlib import contextmanager
import os
import signal
import subprocess
import time


def worker_budget(root, gate):
    # 11.5.1.7 replaces this bridge with shared Python sizing.
    command = {
        "portable": "worker_tool_budget portable",
        "runtime": "worker_tool_budget runtime",
        "editor": "worker_tool_budget editor",
        "matrix": 'resources=$(worker_host_resources) && IFS="|" read -r cpu mem <<< "$resources" && echo "$cpu $mem" && lifecycle_worker_budget "$cpu" "$mem"',
    }[gate]
    result = subprocess.run(
        [
            "bash",
            "-c",
            'source "$1" && ' + command,
            "bash",
            root / "scripts/lib/worker-resources.sh",
        ],
        capture_output=True,
        text=True,
    )
    if result.returncode:
        raise ValueError(result.stderr.strip() or f"could not determine {gate} worker limit")
    return result.stdout


def signal_group(child, signum):
    try:
        os.killpg(child.pid, signum)
    except ProcessLookupError:
        pass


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
            child, stop = self.foreground
            signal_group(child, stop or self.signum)

    def check(self):
        if self.signum:
            raise Cancelled(128 + self.signum)

    @contextmanager
    def start(self, command, *, stop=None, **options):
        self.check()
        previous = self.foreground
        child = subprocess.Popen(command, start_new_session=True, **options)
        try:
            self.foreground = child, stop
            if self.signum:
                self.forward()
            yield child
        finally:
            self.foreground = previous
            if child.poll() is None:
                signal_group(child, stop or signal.SIGTERM)
            child.wait()
        self.check()

    def run(self, log, command, **options):
        with self.start(
            command, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, **options
        ) as child:
            with child.stdout:
                for line in child.stdout:
                    log.line(line.removesuffix(b"\n"))
            status = child.wait()
        if status:
            raise subprocess.CalledProcessError(status, command)


def run_workers(jobs, limit, launch, report, progress, cancellation, *, fail_fast=True):
    """Optionally stop scheduling on failure, drain active jobs, and cancel on interruption."""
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
                if status and fail_fast:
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
