"""Integration stages share the portable supervisor, with independent results per image."""

from contextlib import contextmanager
from datetime import datetime, timezone
import os
from pathlib import Path
import platform
import re
import signal
import subprocess
import sys
import time
import traceback

import resource_ledger as ledger
from runner_log import ROOT, Log, Results, run_directory
from workers import Cancellation, run_workers, worker_budget


def display(path):
    return path.relative_to(ROOT) if path.is_relative_to(ROOT) else path


@contextmanager
def cleanup():
    """Report a second failure without hiding the reason the stage stopped."""
    original = sys.exc_info()[1]
    try:
        yield
    except Exception as exc:
        if original is None:
            raise
        print(f"Cleanup also failed: {exc}", file=sys.stderr)


def directory(gate, suite):
    if os.getenv("JAILBOX_TEST_RUN_REPOSITORY") == str(ROOT):
        gate = os.getenv("JAILBOX_TEST_GATE") or gate
    path = run_directory(ROOT) / gate / suite
    path.mkdir(parents=True, exist_ok=True)
    return path


def optional(*args):
    try:
        return subprocess.check_output(args, text=True, stderr=subprocess.DEVNULL).strip()
    except (OSError, subprocess.CalledProcessError, UnicodeError):
        return ""


def metadata(logs, **fields):
    try:
        with (logs / "meta.env").open("a") as stream:
            for key, value in fields.items():
                print(f'{key}="{value or "unknown"}"', file=stream)
    except OSError:
        pass


def run_meta(logs):
    sha = optional("git", "-C", ROOT, "rev-parse", "HEAD")
    cpu = re.search(r"(?m)^model name\s*:\s*(.+)", optional("cat", "/proc/cpuinfo"))
    try:
        system = platform.freedesktop_os_release()["PRETTY_NAME"]
    except (OSError, KeyError, AttributeError):
        system = ""
    metadata(
        logs,
        RUN_DATE_UTC=datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        JAILBOX_GIT_SHA=sha,
        JAILBOX_GIT_DIRTY=str(bool(optional("git", "-C", ROOT, "status", "--porcelain"))).lower()
        if sha
        else "",
        HOST_UNAME=optional("uname", "-srm"),
        HOST_OS=system,
        HOST_CPU=cpu[1] if cpu else optional("sysctl", "-n", "machdep.cpu.brand_string"),
        HOST_CPUS=os.cpu_count(),
        PODMAN_VERSION=optional("podman", "--version"),
    )


def image_meta(logs, name, ref):
    key = "IMAGE_" + name.upper().replace("-", "_")
    os_name = re.search(
        r'(?m)^PRETTY_NAME="?([^"\n]+)',
        optional("podman", "run", "--rm", ref, "cat", "/etc/os-release"),
    )
    metadata(
        logs,
        **{
            key: ref,
            key + "_DIGEST": optional(
                "podman", "image", "inspect", "--format", "{{index .RepoDigests 0}}", ref
            ),
            key + "_OS": os_name[1] if os_name else "",
        },
    )


class Stage:
    def __init__(self, name, logs, path=None):
        self.name = name
        self.logs = logs
        self.ledger = path
        self.passed = self.failed = 0

    def check(self, condition, message):
        if condition:
            self.passed += 1
            print("PASS", message)
        else:
            self.failed += 1
            print("FAIL", message)
        return condition

    @contextmanager
    def phase(self, label):
        print("Phase started:", label)
        start = time.monotonic()
        status = 1
        try:
            yield
            status = 0
        except subprocess.CalledProcessError as exc:
            status = exc.returncode
            raise
        finally:
            elapsed = int(time.monotonic() - start)
            print(f"Phase finished: {label} · {elapsed}s · status={status}")
            with (self.logs / f"{self.name}.phases").open("a") as stream:
                print(label, elapsed, status, sep="|", file=stream)

    def run(self, *command, **kwargs):
        result = subprocess.run(command, capture_output=True, **kwargs)
        if result.returncode:
            sys.stderr.buffer.write(result.stdout + result.stderr)
            result.check_returncode()
        return result.stdout.decode().rstrip("\n")


def worker(callback):
    def stop(sig, _):
        for s in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
            signal.signal(s, signal.SIG_IGN)
        raise SystemExit(128 + sig)

    for s in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(s, stop)
    _, _, name, logs, path, *args = sys.argv
    stage = Stage(name, Path(logs), Path(path) if path else None)
    try:
        callback(stage, *args)
    except Exception:
        stage.failed += 1
        traceback.print_exc()
    finally:
        (stage.logs / f"{name}.counts").write_text(f"{stage.passed} {stage.failed}\n")
    return int(bool(stage.failed))


class Pool:
    def __init__(self, workload, group, logs, names, *, path=None, limit=None):
        self.names = list(names)
        if (
            not names
            or len(set(names)) != len(names)
            or any(not re.fullmatch("[a-z][a-z0-9-]*", n) for n in names)
        ):
            raise ValueError(f"invalid or duplicate stages {names}")
        self.path = path
        self.group = group
        self.logs = logs
        self.limit = min(len(names), limit or int(worker_budget(ROOT, workload)))
        self.passed = 0
        self.failed = len(names)
        self.failures = self.names.copy()
        self.readers = {}
        self.results = Results(group, Log(nested=True))

    def launch(self, name):
        print("RUN  ", self.group + "/" + name, flush=True)
        path = self.logs / f"{name}.log"
        with path.open("wb") as output:
            self.readers[name] = path.open("rb")
            return subprocess.Popen(
                [
                    sys.executable,
                    ROOT / "tests/lib/run-suite.py",
                    "--stage",
                    self.path or "",
                    sys.executable,
                    "-IBu",
                    Path(sys.argv[0]).resolve(),
                    "--worker",
                    name,
                    self.logs,
                    self.path or "",
                    *self.args,
                ],
                stdout=output,
                stderr=subprocess.STDOUT,
                stdin=subprocess.DEVNULL,
                preexec_fn=ledger.registration(self.path) if self.path else None,
            )

    def drain(self, name):
        stream = self.readers[name]
        while True:
            offset = stream.tell()
            line = stream.readline()
            if not line.endswith(b"\n"):
                stream.seek(offset)
                return
            stamp, sep, phase = line.partition(b"] Phase started: ")
            if sep:
                self.results.log.line(
                    stamp + b"] RUN   " + os.fsencode(f"{self.group}/{name}/") + phase.rstrip()
                )

    def report(self, name, status, seconds):
        counts = self.logs / f"{name}.counts"
        passed, failed = 0, 1
        if counts.exists():
            match = re.fullmatch(r"([0-9]+) ([0-9]+)\n", counts.read_text())
            if match:
                passed, failed = map(int, match.groups())
            if status or failed:
                failed = max(failed, 1)
                counts.write_text(f"{passed} {failed}\n")
        self.passed += passed
        self.failed += failed - 1
        status = status or int(bool(failed))
        self.drain(name)
        self.readers.pop(name).close()
        (self.logs / f"{name}.exit-status").write_text(f"{status}\n")
        with (self.logs / "timings.log").open("a") as f:
            print(f"{name}: status={status}, {seconds}s", file=f)
        self.results.record(name, status, seconds)
        if status or os.getenv("GITHUB_ACTIONS") == "true":
            self.results.log.group(f"{self.group}/{name}", self.logs / f"{name}.log")
        if not status:
            self.failures.remove(name)

    def run(self, *args):
        self.args = args
        cancellation = Cancellation()
        started = time.monotonic()
        interval = 1 if os.getenv("JAILBOX_TEST_PROGRESS_TERMINAL") == "true" else 15
        last = -interval
        drained = -1
        total = len(self.names)

        def progress(active):
            nonlocal last, drained
            elapsed = int(time.monotonic() - started)
            if elapsed == drained:
                return
            drained = elapsed
            for name in self.readers:
                self.drain(name)
            if elapsed - last >= interval:
                last = elapsed
                self.results.log(
                    f"Progress: Stages: {self.results.passed + self.results.failed}/{total} done · {active} running · {self.results.failed} failed · {elapsed}s"
                )

        (self.logs / "resources.log").write_text(f"workers={self.limit}\n")
        self.results.log(f"Stages: {total} total · {self.limit} workers")
        previous = {
            sig: signal.getsignal(sig) for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM)
        }
        cancellation.install()
        try:
            run_workers(
                self.names,
                self.limit,
                self.launch,
                self.report,
                progress,
                cancellation,
                fail_fast=False,
            )
        except (OSError, subprocess.SubprocessError):
            traceback.print_exc()
            return 1
        finally:
            for sig, handler in previous.items():
                signal.signal(sig, handler)
            for reader in self.readers.values():
                reader.close()
            self.results.log(
                f"Progress complete: Stages finished: {self.results.passed + self.results.failed}/{total} · {int(time.monotonic() - started)}s elapsed · logs: {display(self.logs)}"
            )
        return int(bool(self.failures))


def capture(path, *args, **kwargs):
    from runner_log import timestamp

    with (
        path.open("wb") as log,
        subprocess.Popen(args, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, **kwargs) as child,
    ):
        try:
            with child.stdout:
                for line in child.stdout:
                    log.write(timestamp(line.removesuffix(b"\n")) + b"\n")
            return child.wait()
        finally:
            if child.poll() is None:
                child.terminate()
