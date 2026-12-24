"""Claim jobs without shared stdin. Publish a timing only after success."""

from collections import Counter
from contextlib import contextmanager
from pathlib import Path
import sys
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from runner_log import timestamp
from lifecycle.catalog import catalog, Job
from lifecycle.catalog import Fault, RowCase, Inspection, Resume, Removal, Dependency, Reconnect
from lifecycle.fixture import Fixture
from lifecycle.processes import append
from lifecycle.rows import run_row
from lifecycle.faults import sweep
from lifecycle import targeted, relay


def group(key):
    if key.startswith("trace."):
        return "discovery"
    if key.startswith("interrupt."):
        return "interruptions"
    if key.startswith(("failed-", "home-inspection.")):
        return "targeted"
    return "matrix"


def expected(run):
    result = (run / "expected-fixed").read_text().splitlines()
    for path in sorted(run.glob("worker-*/expected-faults")):
        result.extend(path.read_text().splitlines())
    return result


def label(run, key):
    category = group(key)
    cases = [k for k in expected(run) if group(k) == category]
    if category == "interruptions":
        _, command, policy, *_ = key.split(".")
        cases = [k for k in cases if k.startswith(f"interrupt.{command}.{policy}.")]
        category += f" {command}/{policy}"
    elif category == "targeted":
        category += " failures"
    return f"CASE [{category} {cases.index(key) + 1}/{len(cases)}] {key}"


def progress(run):
    total = Counter(map(group, expected(run)))
    done = Counter(
        group(line.split("|")[0])
        for path in run.glob("worker-*/cases")
        for line in path.read_text().splitlines()
    )
    discovering = done["discovery"] < total["discovery"]
    known = " known" if discovering else ""
    parts = [f"{sum(done.values())}/{sum(total.values())}{known} completed"]
    for category in ("matrix", "discovery", "interruptions", "targeted"):
        parts.append(f"{category} {done[category]}/{total[category]}")
        if discovering and category == "interruptions":
            parts[-1] += " known (discovering)"
    return " | ".join(parts)


def report(message):
    sys.stdout.buffer.write(timestamp(message.encode()) + b"\n")
    sys.stdout.buffer.flush()


class Worker(Fixture):
    @contextmanager
    def record(self, key):
        self.cancel.check()
        self.case = self.log / key
        self.case.mkdir()
        started = time.monotonic()
        report(label(self.log.parent, key))
        try:
            yield
            self.cancel.check()
        except BaseException:
            report(f"FAIL [{key}]")
            raise
        elapsed = int(time.monotonic() - started)
        append(self.log / "cases", f"{key}|{elapsed}")
        report(f"PASS [{key}] {elapsed}s")

    def execute(self, job):
        if isinstance(job, Fault):
            sweep(self, job)
            return
        for case in job.cases:
            with self.record(case.name):
                match case:
                    case RowCase(row, command):
                        run_row(self, row, command, self.selected)
                    case Resume(policy, missing):
                        targeted.failed_resume(self, policy, missing)
                    case Removal():
                        targeted.removal(self)
                    case Dependency(state):
                        targeted.dependency(self, state)
                    case Inspection(policy, command):
                        targeted.inspection(self, policy, command)
                    case Reconnect(mode):
                        relay.reconnect(self, mode)
                    case _:
                        raise ValueError(case)


def queue(run, jobs, callback, cancel):
    for job in jobs:
        cancel.check()
        claim = run / "claims" / job.key
        try:
            claim.mkdir()
        except FileExistsError:
            if not claim.is_dir():
                raise
            continue
        if (run / "stop").exists():
            break
        started = time.monotonic()
        callback(job)
        cancel.check()
        (run / "done" / job.key).write_text(f"{job.key}|{int(time.monotonic() - started)}\n")


def main(args):
    log, fixture, ledger, core = map(Path, args[:4])
    run = log.parent
    worker = Worker(fixture, log, ledger)
    worker.cancel.install()
    jobs = catalog(args[5:], int(args[4]))
    worker.selected = {
        (case.row.key, case.command)
        for job in jobs
        if isinstance(job, Job)
        for case in job.cases
        if isinstance(case, RowCase)
    }
    by_key = {job.key: job for job in jobs}
    selected = [by_key[line] for line in (run / "jobs").read_text().splitlines()]
    worker.setup(core)
    queue(run, selected, worker.execute, worker.cancel)


if __name__ == "__main__":
    main(sys.argv[1:])
