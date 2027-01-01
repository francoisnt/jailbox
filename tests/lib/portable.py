"""Discover product and harness suites and run them with shared test binaries."""

import os
from pathlib import Path
import re
import tempfile
import time

from runner_log import Results
from workers import run_workers, supervise
from worker_resources import worker_budget

GROUPS = ("unit", "harness/parallel", "harness/exclusive")


def catalog(tests, gate, names=()):
    discovered = {}
    for group in GROUPS:
        for path in sorted((tests / group).iterdir()):
            if path.suffix == ".sh":
                raise ValueError(f"Portable suites must be Python: tests/{group}/{path.name}")
            if path.suffix != ".py" or path.is_symlink() or not path.is_file():
                continue
            if not re.fullmatch("[a-z_][a-z0-9_]*", path.stem):
                raise ValueError(f"Invalid portable suite: tests/{group}/{path.name}")
            if path.stem in discovered:
                raise ValueError(f"Duplicate portable suite name: {path.name}")
            discovered[path.stem] = path.relative_to(tests)

    def unreadable(error):
        raise error

    for directory, _, files in os.walk(tests / "harness", onerror=unreadable):
        group = Path(directory).relative_to(tests)
        if str(group) not in GROUPS:
            for name in files:
                if name.endswith((".py", ".sh")):
                    raise ValueError(f"Unclassified harness suite: tests/{group}/{name}")

    excluded = set()
    if gate == "dev":
        for name in (tests / "lib/dev-exclude.txt").read_text().splitlines():
            if not name or name.startswith("#"):
                continue
            path = discovered.get(Path(name).stem)
            if not path or name != path.name or path in excluded:
                raise ValueError(f"Invalid dev exclusion: {name}")
            excluded.add(path)
        for name in names:
            path = discovered.get(Path(name).stem)
            if not path or name not in (path.stem, path.name):
                raise ValueError(f"unknown portable suite: {name}")
            excluded.discard(path)
    return [path for path in discovered.values() if path not in excluded]


def suite_pool(tests, suites, run, workers, results, cancellation, env):
    for group in GROUPS:
        (run / group).mkdir(parents=True, exist_ok=True)
    gate, log = results.gate, results.log
    counts = Results(gate, log)
    fail_fast = env.get("JAILBOX_TEST_KEEP_GOING") != "true"
    start = time.monotonic()
    interval = log.interval
    last = -interval

    def elapsed():
        return int(time.monotonic() - start)

    def progress(active):
        nonlocal last
        if elapsed() - last >= interval:
            last = elapsed()
            log(
                f"Progress: {gate}: {counts.passed + counts.failed}/{len(suites)} done · "
                f"{active} running · {counts.failed} failed · {last}s"
            )

    def launch(path):
        return supervise(
            ["python3", "-I", "-B", tests / path],
            run / f"{path}.log",
            env=dict(env, JAILBOX_TEST_JOB_LIMIT="1", JAILBOX_TEST_KEEP_GOING="false"),
        )

    def report(path, status, seconds):
        with (run / "timings").open("a") as stream:
            print(f"{path}|{status}|{seconds}", file=stream)
        name = str(path.with_suffix(""))
        counts.record(name, status, seconds)
        if status:
            log(f"Rerun: tests/run dev {path.stem}")
        if status or env.get("GITHUB_ACTIONS") == "true":
            log.group(f"{gate}/{name}", run / f"{path}.log")

    log(
        f"{gate}: {workers} shared workers; exclusive harness suites run individually · logs: {run}"
    )
    try:
        for exclusive, limit in ((False, workers), (True, 1)):
            jobs = [p for p in suites if (str(p.parent) == "harness/exclusive") == exclusive]
            run_workers(jobs, limit, launch, report, progress, cancellation, fail_fast=fail_fast)
            if counts.failed and fail_fast:
                break
    finally:
        results.passed += counts.passed
        results.failed += counts.failed
        (run / "summary").write_text(f"{counts.passed}|{counts.failed}\n")
        log(
            f"Progress complete: {gate} suites: {counts.passed + counts.failed}/{len(suites)} "
            f"completed · {elapsed()}s · logs: {run}"
        )


def run_suites(root, suites, run, results, cancellation):
    workers = worker_budget("portable")
    build = root / "scripts/build-programs.sh"
    with tempfile.TemporaryDirectory() as directory:
        core = Path(directory) / "jailcore"
        wrapper = Path(directory) / "wrapper.test"
        for option, path in (("--matrix-core", core), ("--wrapper-tests", wrapper)):
            cancellation.run(results.log, ["bash", build, option, path])
        env = dict(os.environ, CONVERGENCE_TEST_CORE=str(core), WRAPPER_TESTS=str(wrapper))
        suite_pool(root / "tests", suites, run, workers, results, cancellation, env)
