"""Coordinate isolated worker projects and check coverage after all workers exit."""

from pathlib import Path
from contextlib import contextmanager
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time

from runner_log import ROOT, Log, run_directory
from workers import Cancellation, run_workers, worker_budget
from project_identity import prefix
from process_identity import identities_gone, running_identity
from .catalog import catalog, declarations, fixed, history, ordered, shard_jobs
from .coverage import collect, verify, write
from .fixture import subnet_offset
from .processes import registration, require
from .worker import progress

HERE = Path(__file__).resolve().parent
WORKER = HERE / "worker.py"
BUILD = ROOT / "scripts/build-programs.sh"


def worker_count():
    override = os.environ.get("JAILBOX_LIFECYCLE_JOBS")
    if override:
        if not re.fullmatch(r"[1-9]|1[0-6]", override):
            raise ValueError("JAILBOX_LIFECYCLE_JOBS must be 1 through 16")
        return int(override), "explicit override"
    cpus, memory, count = worker_budget(ROOT, "matrix").split()
    return (
        int(count),
        f"auto: {cpus} CPUs, {int(memory) // 1024} MiB available; budget 2 CPUs + 2048 MiB per worker, reserve 1024 MiB",
    )


def prepare(cancel, log):
    if sys.platform != "linux":
        raise ValueError("Linux is required")
    for tool in ("podman", "ssh", "ssh-keygen", "git"):
        if not shutil.which(tool):
            raise ValueError(f"{tool} is required")
    try:
        cancel.run(log, ["podman", "image", "exists", "jailbox-test-debian"])
    except subprocess.CalledProcessError as exc:
        if exc.returncode != 1:
            raise
        raise ValueError(
            "Missing jailbox-test-debian. Run tests/integration/wrapper-images.sh --prepare-only debian first."
        ) from exc
    # A shared cache tag prevents one worker's clean racing another's build.
    with tempfile.TemporaryDirectory() as directory:
        binary = Path(directory) / "wrapper.test"
        cancel.run(log, ["bash", BUILD, "--wrapper-tests", binary])
        cancel.run(log, [binary, "-test.run", "^TestWrapperProxy$", "--", ROOT / "src"])


def occupied():
    names = subprocess.check_output(
        ["podman", "network", "ls", "--format", "{{.Name}}"], text=True
    ).splitlines()
    if not names:
        return set()
    networks = json.loads(subprocess.check_output(["podman", "network", "inspect", *names]))
    result = set()
    for network in networks:
        for subnet in network.get("subnets") or []:
            match = re.fullmatch(r"10\.240\.([0-9]{1,3})\.0/24", subnet["subnet"])
            if match:
                result.add(int(match[1]) - 1)
    return result


def allocate(used):
    for _ in range(100):
        path = Path(tempfile.mkdtemp(dir="/tmp", prefix="jailbox-e2e-lifecycle.")).resolve()
        offset = subnet_offset(prefix(path / "project"))
        pair = {offset, (offset + 7) % 200}
        if used.isdisjoint(pair):
            used.update(pair)
            return path
        path.rmdir()
    raise ValueError("could not allocate distinct worker identities with free subnets")


# Temporary bridge to the shared exact-name ledger until 11.5.1.3.
def ledger_call(script, *args):
    return subprocess.check_output(
        [
            "bash",
            "-c",
            'set -euo pipefail; source "$1"; shift; ' + script,
            "bash",
            HERE.parent / "resource-ledger.sh",
            *args,
        ],
        text=True,
        start_new_session=True,
    ).strip()


def begin():
    return Path(
        ledger_call(
            'ledger_begin_run lifecycle-pool "$1"; ledger_prune_stale_runs >&2; echo "$LEDGER_FILE"',
            str(os.getpid()),
        )
    ).absolute()


def record(ledger, fixture):
    project = fixture / "project"
    ledger_call(
        'LEDGER_FILE=$1; ledger_record_project_resources "$2"; ledger_record network "$3"',
        ledger,
        project,
        prefix(project) + "-fixture-extra",
    )


def cleanup(ledger, fixtures):
    # One ledger protects all worker tags and their shared image layers. Avoid
    # spawning a shell per owner when checking thousands of exited commands.
    if sys.platform == "linux":
        owners = []
        header, *lines = ledger.read_text().splitlines()
        require(header.startswith(f"run {os.getpid()} "), "unexpected lifecycle ledger")
        require(running_identity(os.getpid()), "cannot observe lifecycle owners")
        for line in lines:
            if line.split()[:1] == ["owner"]:
                _, pid, start = line.split()
                require(pid.isdecimal() and start.isdecimal(), "unknown lifecycle owner")
                owners.append((int(pid), start))
        safe = identities_gone(owners)
    else:
        safe = ledger_call('ledger_file_state "$1" owners', ledger) == "ended"
    require(safe, "a lifecycle owner is still active, preserving its resources and ledger")
    print(ledger_call('ledger_sweep_file "$1" "lifecycle worker"', ledger), flush=True)
    require(not ledger.exists(), f"cleanup incomplete, preserving fixtures and {ledger}")
    for fixture in fixtures:
        shutil.rmtree(fixture)


def pool(run, fixtures, ledger, core, commands, sample, cancel, log):
    logs = []
    for index in range(len(fixtures)):
        path = run / f"worker-{index + 1}"
        path.mkdir()
        for file in ("cases", "expected-faults", "worker.log"):
            (path / file).touch()
        logs.append(path)

    def launch(index):
        path = logs[index]
        with (path / "worker.log").open("wb") as output:
            return subprocess.Popen(
                [
                    sys.executable,
                    "-I",
                    "-B",
                    WORKER,
                    path,
                    fixtures[index],
                    ledger,
                    core,
                    str(sample),
                    *commands,
                ],
                start_new_session=True,
                preexec_fn=registration(ledger),
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
            )

    offsets = {}

    def drain(path):
        with (path / "worker.log").open("rb") as stream:
            stream.seek(offsets.get(path, 0))
            for line in stream:
                if not line.endswith(b"\n"):
                    break
                offsets[path] = stream.tell()
                match = re.match(rb"^(\[.*?Z\] (?:PASS|FAIL)) \[(.*?)\](.*)", line)
                if match:
                    log.line(match[1] + b"  matrix/" + match[2] + match[3])

    failed = 0

    def report(index, status, elapsed):
        nonlocal failed
        path = logs[index]
        drain(path)
        if status:
            failed += 1
            if failed == 1:
                (run / "stop").touch()
                log("Lifecycle: a worker failed; other workers finish their current job and stop.")
            log(f"FAIL  matrix/{path.name} (exit {status}) {elapsed}s")
            log.group("matrix/" + path.name, path / "worker.log")

    start = time.monotonic()
    interval = 1 if log.terminal or os.getenv("JAILBOX_TEST_PROGRESS_TERMINAL") == "true" else 15
    last = -interval
    drained = -1

    def update(active):
        nonlocal last, drained
        elapsed = int(time.monotonic() - start)
        if elapsed != drained:
            drained = elapsed
            for path in logs:
                drain(path)
        if elapsed - last >= interval:
            last = elapsed
            log(
                f"Progress: Matrix: {progress(run)} · {active} running · {failed} failed · {elapsed}s"
            )

    try:
        run_workers(range(len(logs)), len(logs), launch, report, update, cancel)
    finally:
        collect(run, logs)
        log("Progress complete: Lifecycle: " + progress(run))
    require(not failed, f"worker failure or incomplete coverage; inspect {run}")


@contextmanager
def resources(count, used, cancel, log):
    fixtures = []
    ledger = begin()
    try:
        for _ in range(count):
            cancel.check()
            fixture = allocate(used)
            fixtures.append(fixture)
            record(ledger, fixture)
        yield fixtures, ledger
    except BaseException:
        try:
            cleanup(ledger, fixtures)
        except Exception as exc:
            log(f"Lifecycle cleanup also failed: {exc}")
        raise
    else:
        cleanup(ledger, fixtures)


def execute(run, jobs, times, commands, count, shard, sample, cancel, log):
    start = time.monotonic()
    result = 1
    summary = run / ("sample-summary" if sample else "run-summary")
    try:
        (run / "claims").mkdir()
        (run / "done").mkdir()
        write(run / "catalog", (j.record() for j in jobs))
        write(run / "jobs", (j.key for j in ordered(jobs, times)))
        write(run / "expected-fixed", fixed(jobs))
        log(f"Lifecycle: {len(jobs)} jobs, {count} workers; logs: {run}")
        with tempfile.TemporaryDirectory(dir="/tmp", prefix="jailbox-matrix.") as build:
            core = Path(build) / "jailbox-core"
            cancel.run(log, ["bash", BUILD, "--matrix-core", core])
            used = occupied()
            cancel.check()
            with resources(count, used, cancel, log) as (fixtures, ledger):
                pool(run, fixtures, ledger, core, commands, sample, cancel, log)
                verify([run], jobs, not shard and not sample)
        cancel.check()
        result = 0
    finally:
        elapsed = int(time.monotonic() - start)
        summary.write_text(
            f"workers={count}\nelapsed_seconds={elapsed}\nexit_status={result}\n"
            + (f"shard={shard}\n" if shard else "")
        )
        log(f"Lifecycle elapsed including setup and cleanup: {elapsed}s; summary: {summary}")


def main(args):
    try:
        run_matrix(args)
    except (ValueError, OSError, subprocess.CalledProcessError) as exc:
        raise SystemExit(f"Lifecycle: {exc}") from exc


def run_matrix(args):
    cancel = Cancellation()
    cancel.install()
    log = Log(nested=os.getenv("JAILBOX_TEST_LOG_ACTIVE") == "true")
    if args not in ([], ["--sample-50"], ["--sample-150"]):
        raise ValueError("usage: tests/integration/lifecycle-state.py [--sample-50|--sample-150]")
    sample = int(args[0].split("-")[-1]) if args else 0
    shard = os.getenv("JAILBOX_LIFECYCLE_SHARD", "")
    if sample and shard:
        raise ValueError("lifecycle samples cannot be sharded")
    commands = declarations()
    jobs = catalog(commands, sample)
    times = {} if sample else history(os.getenv("JAILBOX_LIFECYCLE_TIMINGS") or HERE / "timings")
    jobs = shard_jobs(jobs, times, shard)
    count, reason = worker_count()
    log("Worker selection: " + reason)
    prepare(cancel, log)
    run = run_directory(ROOT) / "matrix/lifecycle"
    run.mkdir(parents=True)
    execute(run, jobs, times, commands, count, shard, sample, cancel, log)
    title = (
        f"{sample}-case sample"
        if sample
        else "constructed-state matrix" + (f" shard {shard}" if shard else "")
    )
    partial = " (partial coverage)" if sample or shard else ""
    log(f"Lifecycle {title} passed{partial}; logs: {run}")
    cancel.check()
