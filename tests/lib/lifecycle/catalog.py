"""Jobs own fixed cases. Timing history can only reorder or partition whole jobs."""

from dataclasses import dataclass, replace
from pathlib import Path
import re
import sys

from runner_log import ROOT
from .contracts import Row, BOOL, CONTRACTS, PIECES, ROWS, SCENARIOS, SSH_CLEANUP, applies, validate

sys.path.insert(0, str(ROOT / "scripts/lib"))
import public_api


@dataclass(frozen=True)
class RowCase:
    row: Row
    command: str

    @property
    def name(self):
        return f"{self.row.key}.{self.command}"


@dataclass(frozen=True)
class Inspection:
    policy: str
    command: str

    @property
    def name(self):
        return f"home-inspection.{self.policy}.{self.command}"


@dataclass(frozen=True)
class Resume:
    policy: str
    missing: bool

    @property
    def name(self):
        return f"failed-resume.{self.policy}.missing-proxy-{str(self.missing).lower()}"


@dataclass(frozen=True)
class Dependency:
    state: str

    @property
    def name(self):
        return "failed-create." + self.state


@dataclass(frozen=True)
class Reconnect:
    mode: str

    @property
    def name(self):
        return "reconnect." + self.mode


@dataclass(frozen=True)
class Removal:
    name = "failed-new-container-cleanup"


@dataclass(frozen=True)
class Job:
    key: str
    cases: tuple[RowCase | Inspection | Resume | Dependency | Reconnect | Removal, ...]

    def names(self):
        return [case.name for case in self.cases]

    def record(self):
        # Retain the full contract in the artifact for comparison across runs.
        first = self.cases[0]
        if isinstance(first, RowCase):
            return "|".join((self.key, "row", *first.row))
        if isinstance(first, Reconnect):
            return f"{self.key}|special|reconnect|{first.mode}"
        return f"{self.key}|special|{self.key}"


@dataclass(frozen=True)
class Fault:
    command: str
    policy: str
    piece: int = 1
    count: int = 1

    @property
    def scenario(self):
        suffix = f".p{self.piece}" if self.count > 1 else ""
        return f"{self.command}.{self.policy}{suffix}"

    @property
    def key(self):
        return "fault." + self.scenario

    @property
    def discovery(self):
        return "trace." + self.scenario

    def names(self):
        return [self.discovery]

    def record(self):
        split = f"|{self.piece}|{self.count}" if self.count > 1 else ""
        return f"{self.key}|fault|{self.command}|{self.policy}{split}"

    def interruptions(self, events):
        command, policy = self.command, self.policy
        piece, count = self.piece, self.count
        if not 1 <= piece <= count <= 9:
            raise ValueError("invalid piece")
        points = [i for i, event in enumerate(events, 1) if applies(command, policy, event)]
        for i in points[(piece - 1) * len(points) // count : piece * len(points) // count]:
            for fault in ("before", "after", "barrier"):
                yield f"interrupt.{command}.{policy}.{i}.{fault}", i, fault


def declarations():
    return public_api.command_names(public_api.surface(), "lifecycle")


def catalog(commands, sample=0):
    validate(commands)
    jobs = []
    for row in ROWS:
        cases = tuple(
            RowCase(row, cmd)
            for cmd in commands
            if (
                CONTRACTS[cmd] != "reset"
                if sample
                else CONTRACTS[cmd] == "launch"
                or not row.key.startswith("ssh-")
                or row.key in SSH_CLEANUP
            )
        )
        jobs.append(Job("row." + row.key, cases))
    inspection = Job(
        "inspection",
        tuple(
            Inspection(policy, cmd)
            for policy in BOOL
            for cmd in commands
            if not sample or CONTRACTS[cmd] != "reset"
        ),
    )
    if sample:
        if sample == 150:
            if len(fixed(jobs)) != 144 or len(inspection.cases) != 6:
                raise ValueError("150-case sample requires 144 row cases and six inspections")
            return [*jobs, inspection]
        if sample != 50 or len(fixed(jobs)) < 50:
            raise ValueError("invalid lifecycle sample")
        remaining = sample
        selected = []
        for job in jobs:
            selected.append(replace(job, cases=job.cases[:remaining]))
            remaining -= len(selected[-1].cases)
            if not remaining:
                break
        return selected
    for cmd in commands:
        for policy in SCENARIOS[cmd]:
            pieces = PIECES.get(f"{cmd}.{policy}", 1)
            jobs.extend(Fault(cmd, policy, i, pieces) for i in range(1, pieces + 1))
    jobs.extend(
        [
            Job("resume", tuple(Resume(p, m) for p in BOOL for m in (False, True))),
            Job("removal", (Removal(),)),
            Job("dependency", (Dependency("networks-only"), Dependency("missing-dev"))),
            inspection,
        ]
    )
    for mode in ("hold", "direct", "lifecycle"):
        case = Reconnect(mode)
        jobs.append(Job(case.name, (case,)))
    return jobs


def fixed(jobs):
    return [name for job in jobs for name in job.names()]


def history(path):
    result = {}
    for line in Path(path).read_text().splitlines():
        if not re.fullmatch(r"[a-z][a-z0-9.-]*\|[0-9]{1,9}", line):
            raise ValueError(f"Invalid lifecycle timing record: {line}")
        key, seconds = line.split("|")
        result[key] = int(seconds)
    return result


def ordered(jobs, times):
    def priority(job):
        default = 10**9 if isinstance(job, Fault) else 100 if job.key == "inspection" else 0
        return -times.get(job.key, default), job.key

    return sorted(jobs, key=priority)


def shard_jobs(jobs, times, shard):
    if not shard:
        return jobs
    parts = shard.split("/")
    if not re.fullmatch("[1-9][0-9]?/[1-9][0-9]?", shard) or int(parts[0]) > int(parts[1]):
        raise ValueError(
            "JAILBOX_LIFECYCLE_SHARD must be INDEX/COUNT with 1 <= INDEX <= COUNT <= 99"
        )
    index, count = map(int, parts)
    loads = [0] * count
    selected = []
    for job in sorted(jobs, key=lambda j: (-times.get(j.key, 60), j.key)):
        slot = loads.index(min(loads))
        loads[slot] += times.get(job.key, 60)
        if slot == index - 1:
            selected.append(job)
    return selected
