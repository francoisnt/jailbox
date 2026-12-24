"""Discover product and harness suites and run them with shared test binaries."""

import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time

from runner_log import Results
from workers import run_workers

GROUPS = ("unit", "harness/parallel", "harness/exclusive")


def catalog(tests, gate, names=()):
    discovered = {}
    for group in GROUPS:
        for path in sorted((tests / group).iterdir()):
            if path.suffix not in (".sh", ".py") or path.is_symlink() or not path.is_file():
                continue
            if not re.fullmatch("[a-z0-9-]+", path.stem):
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
            # Keep existing dev foo.sh invocations working after a suite migrates.
            if not path or name not in (path.stem, path.name, path.stem + ".sh"):
                raise ValueError(f"unknown portable suite: {name}")
            excluded.discard(path)
    return [path for path in discovered.values() if path not in excluded]


def worker_limit(root):
    # Share sizing with the Bash pools until lint migrates in 11.5.1.7.
    result = subprocess.run(
        [
            "bash",
            "-c",
            'source "$1" && worker_tool_budget portable',
            "bash",
            root / "scripts/lib/worker-resources.sh",
        ],
        capture_output=True,
        text=True,
    )
    if result.returncode:
        raise ValueError(result.stderr.strip() or "could not determine portable worker limit")
    return int(result.stdout)


def suite_pool(tests, suites, run, workers, results, cancellation, env):
    for group in GROUPS:
        (run / group).mkdir(parents=True, exist_ok=True)
    gate, log = results.gate, results.log
    counts = Results(gate, log)
    start = time.monotonic()
    interval = 1 if log.terminal else 15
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
        command = ["bash"] if path.suffix == ".sh" else ["python3", "-I", "-B"]
        with (run / f"{path}.log").open("wb") as output:
            return subprocess.Popen(
                [sys.executable, Path(__file__).with_name("run-suite.py"), *command, tests / path],
                env=dict(env, JAILBOX_TEST_JOB_LIMIT="1"),
                stdout=output,
                stderr=subprocess.STDOUT,
                stdin=subprocess.DEVNULL,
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
            run_workers(jobs, limit, launch, report, progress, cancellation)
            if counts.failed:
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
    workers = worker_limit(root)
    build = root / "scripts/build-programs.sh"
    with tempfile.TemporaryDirectory() as directory:
        core = Path(directory) / "jailbox-core"
        wrapper = Path(directory) / "wrapper.test"
        for option, path in (("--matrix-core", core), ("--wrapper-tests", wrapper)):
            cancellation.run(results.log, ["bash", build, option, path])
        env = dict(os.environ, CONVERGENCE_TEST_CORE=str(core), WRAPPER_TESTS=str(wrapper))
        suite_pool(root / "tests", suites, run, workers, results, cancellation, env)
