"""Startup estimates for complete worker workloads. All memory values are KiB."""

import os
from pathlib import Path
import re
import subprocess
import sys
from typing import NamedTuple


class Resources(NamedTuple):
    cpus: int
    memory: int


MIB = 1024
MAX_WORKERS = 16
# CPU and memory per worker, then memory reserved for the coordinator and host.
ALLOWANCES = {
    "portable": (1, 256 * MIB, 512 * MIB),
    "runtime": (2, 2048 * MIB, 1024 * MIB),
    "matrix": (2, 2048 * MIB, 1024 * MIB),
    "editor": (2, 4096 * MIB, 1024 * MIB),
}


def job_limit(name, value):
    if not re.fullmatch(r"[1-9][0-9]?", value) or int(value) > MAX_WORKERS:
        raise ValueError(f"{name} must be 1 through {MAX_WORKERS}")
    return int(value)


def worker_budget(gate, resources=None):
    limit = MAX_WORKERS
    if gate != "matrix" and (value := os.getenv("JAILBOX_TEST_JOB_LIMIT")):
        limit = job_limit("JAILBOX_TEST_JOB_LIMIT", value)
    cpus, memory = resources or host_resources()
    cpu_cost, memory_cost, reserve = ALLOWANCES[gate]
    return max(1, min(limit, cpus // cpu_cost, (memory - reserve) // memory_cost))


def read_optional(path):
    try:
        return path.read_text().strip()
    except (OSError, UnicodeError):
        return ""


def linux_resources(proc, cgroup, cpus):
    info = read_optional(proc / "meminfo")
    available = re.search(r"^MemAvailable:[ \t]+([0-9]{1,12})\b", info, re.M)
    memory = int(available[1]) if available else 0
    entry = re.search(r"^0::(/.*)$", read_optional(proc / "self/cgroup"), re.M)
    if not entry or ".." in Path(entry[1]).parts:
        return Resources(1, 0)
    directory = cgroup / entry[1].lstrip("/")
    if not directory.is_dir():
        return Resources(1, 0)
    # A parent may impose a tighter limit, including the namespace root.
    while True:
        cpu = directory / "cpu.max"
        if cpu.is_file():
            value = read_optional(cpu)
            if match := re.fullmatch(r"([0-9]{1,12})\s+([1-9][0-9]{0,11})", value):
                cpus = min(cpus, max(1, int(match[1]) // int(match[2])))
            elif not value.startswith("max "):
                cpus = 1
        maximum = directory / "memory.max"
        if maximum.is_file() and (limit := read_optional(maximum)) != "max":
            used = read_optional(directory / "memory.current")
            if all(re.fullmatch("[0-9]{1,15}", s) for s in (limit, used)):
                memory = min(memory, max(0, int(limit) - int(used)) // 1024)
            else:
                memory = 0
        if directory == cgroup:
            return Resources(cpus, memory)
        directory = directory.parent


def macos_memory(stats):
    size = re.search(r"page size of ([0-9]+) bytes", stats)
    pages = re.findall(r"^Pages (free|inactive|speculative):\s*([0-9]+)\.?$", stats, re.M)
    if not size or len(pages) != 3 or len(dict(pages)) != 3:
        return 0
    return sum(int(value) for _, value in pages) * int(size[1]) // 1024


def host_resources():
    if sys.platform == "linux":
        try:
            cpus = len(os.sched_getaffinity(0))
        except OSError:
            cpus = 1
        return linux_resources(Path("/proc"), Path("/sys/fs/cgroup"), cpus)
    if sys.platform == "darwin":
        try:
            memory = macos_memory(subprocess.check_output(["vm_stat"], text=True))
        except (OSError, ValueError, subprocess.CalledProcessError):
            memory = 0
        return Resources(os.cpu_count() or 1, memory)
    return Resources(1, 0)
