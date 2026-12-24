"""Rebuild expected coverage from declarations and healthy operation traces."""

import re
from .catalog import Fault, catalog, declarations, fixed
from .contracts import COVERED_BY, applies, require_trace


def write(path, lines):
    path.write_text("".join(line + "\n" for line in lines))


def keys(records):
    result = []
    for record in records:
        key, seconds = record.split("|")
        if not seconds.isdecimal():
            raise ValueError(f"invalid timing: {record}")
        result.append(key)
    return sorted(result)


def collect(run, logs):
    timings = sorted(
        line for file in (run / "done").iterdir() for line in file.read_text().splitlines()
    )
    cases = sorted(line for log in logs for line in (log / "cases").read_text().splitlines())
    expected = (run / "expected-fixed").read_text().splitlines()
    for log in logs:
        expected.extend((log / "expected-faults").read_text().splitlines())
    write(run / "timings", timings)
    write(
        run / "expected-jobs",
        sorted(row.split("|")[0] for row in (run / "catalog").read_text().splitlines()),
    )
    write(run / "completed-jobs", keys(timings))
    write(run / "expected-cases", sorted(expected))
    write(run / "case-timings", cases)
    write(run / "completed-cases", keys(cases))


def equal(actual, expected, label):
    if sorted(actual) != sorted(expected):
        raise ValueError(f"incomplete or duplicate {label}: {set(actual) ^ set(expected)}")


def focused(traces):
    for key, events in traces.items():
        cmd, policy = key.split(".")
        skipped = [event for event in events if not applies(cmd, policy, event)]
        if not skipped:
            continue
        if key not in COVERED_BY:
            raise ValueError(f"{key} skips steps without a covering sweep")
        covering = COVERED_BY[key]
        if covering is None:
            continue
        remaining = iter(traces[covering])
        for event in skipped:
            if event not in remaining:
                raise ValueError(
                    f"{key} skips a step that {covering} does not perform in order: {event}"
                )


def verify(runs, jobs, complete):
    by_record = {job.record(): job for job in jobs}
    records = []
    traces = {}
    for run in runs:
        listing = (run / "catalog").read_text().splitlines()
        records.extend(listing)
        selected = [by_record[line] for line in listing]
        paths = list(run.glob("worker-*/trace.*/events"))
        equal(
            [path.parent.name for path in paths],
            [job.discovery for job in selected if isinstance(job, Fault)],
            "discovery traces",
        )
        discovery = {path.parent.name: path for path in paths}
        expected = fixed(selected)
        equal((run / "expected-fixed").read_text().splitlines(), expected, "fixed cases")
        for job in selected:
            if not isinstance(job, Fault):
                continue
            cmd, policy = job.command, job.policy
            events = discovery[job.discovery].read_text().splitlines()
            require_trace(cmd, policy, events)
            expected.extend(case for case, _, _ in job.interruptions(events))
            neutral = [
                re.sub(r"jailbox-project-[0-9a-f]{12}(?=-|$)", "jailbox-project-HASH", e)
                for e in events
            ]
            key = f"{cmd}.{policy}"
            if traces.setdefault(key, neutral) != neutral:
                raise ValueError(f"pieces of {key} recorded different operations")
            if job.count > 1:
                write(run / ("piece-" + job.discovery), neutral)
        for name, items in (("jobs", [j.key for j in selected]), ("cases", expected)):
            for prefix in ("expected", "completed"):
                file = run / f"{prefix}-{name}"
                equal(file.read_text().splitlines(), items, file)
            file = run / ("timings" if name == "jobs" else "case-timings")
            equal(keys(file.read_text().splitlines()), items, file)
    equal(records, list(by_record), "job catalog")
    if complete:
        focused(traces)


def check_shards(count, logs):
    if not re.fullmatch("[1-9][0-9]?", count):
        raise ValueError("invalid shard count")
    required = {f"{i}/{count}" for i in range(1, int(count) + 1)}
    runs = {}
    for summary in logs.glob("**/matrix/lifecycle/run-summary"):
        lines = summary.read_text().splitlines()
        (shard,) = [line[6:] for line in lines if line.startswith("shard=")]
        if shard not in required or shard in runs:
            raise ValueError(f"wrong or duplicate shard {shard}")
        if [line for line in lines if line.startswith("exit_status=")] != ["exit_status=0"]:
            raise ValueError(f"shard {shard} did not pass")
        runs[shard] = summary.parent
    if required != runs.keys():
        raise ValueError(f"missing shards: {required - runs.keys()}")
    verify(runs.values(), catalog(declarations()), True)
