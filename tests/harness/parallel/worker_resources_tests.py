import os
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from tool_case import Tools
from worker_resources import linux_resources, macos_memory, worker_budget
from lifecycle.pool import worker_count


class Resources(Tools):
    def test_limits(self):
        with patch.dict(os.environ, JAILBOX_TEST_JOB_LIMIT=""):
            for workload, expected in [
                ("portable", 8),
                ("runtime", 3),
                ("editor", 1),
                ("matrix", 3),
            ]:
                self.assertEqual(worker_budget(workload, (8, 8388608)), expected)
            for cpu, memory, expected in [
                (2, 8388608, 2),
                (8, 0, 1),
                (8, 524287, 1),
                (8, 1280 * 1024 - 1, 2),
                (8, 1280 * 1024, 3),
                (64, 67108864, 16),
            ]:
                self.assertEqual(worker_budget("portable", (cpu, memory)), expected)
            for name, limit in [("runtime", 1), ("portable", 3)]:
                os.environ["JAILBOX_TEST_JOB_LIMIT"] = str(limit)
                self.assertEqual(worker_budget(name, (8, 8388608)), limit)
            os.environ["JAILBOX_TEST_JOB_LIMIT"] = "bad"
            with self.assertRaises(ValueError):
                worker_budget("portable")
        for cpu, memory, expected in [
            (16, 64 << 20, 8),
            (32, 16 << 20, 7),
            (64, 128 << 20, 16),
            (1, 0, 1),
            (8, (5 << 20) - 1, 1),
            (8, 9 << 20, 4),
        ]:
            self.assertEqual(worker_budget("matrix", (cpu, memory)), expected)

    def test_override(self):
        with patch.dict(os.environ, JAILBOX_LIFECYCLE_JOBS="16", JAILBOX_TEST_JOB_LIMIT="1"):
            self.assertEqual(worker_count(), (16, "explicit override"))
            for value in ("0", "17", "01", "bad"):
                os.environ["JAILBOX_LIFECYCLE_JOBS"] = value
                with self.assertRaises(ValueError):
                    worker_count()

    def test_macos(self):
        data = """Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               100.
Pages active:                             999.
Pages inactive:                           200.
Pages speculative:                         10.
"""
        self.assertEqual(macos_memory(data), 4960)
        self.assertEqual(macos_memory("unknown"), 0)

    def test_linux(self):
        def check(cpu_expected, memory, cpu=16):
            self.assertEqual(
                linux_resources(self.project / "proc", self.project / "cgroup", cpu),
                (cpu_expected, memory),
            )

        for name, value in {
            "proc/meminfo": "MemAvailable: 67108864 kB",
            "proc/self/cgroup": "0::/parent/child",
            "cgroup/parent/child/cpu.max": "max 100000",
            "cgroup/parent/cpu.max": "600000 100000",
            "cgroup/parent/child/memory.max": "max",
            "cgroup/parent/memory.max": 12 << 30,
            "cgroup/parent/memory.current": 2 << 30,
        }.items():
            self.put(name, f"{value}\n")
        check(6, 10 << 20)
        check(2, 10 << 20, 2)
        self.put("cgroup/cpu.max", "broken\n")
        check(1, 10 << 20)
        self.put("cgroup/cpu.max", "150000 100000\n")
        self.put("cgroup/memory.max", f"{8 << 30}\n")
        check(1, 0)
        self.put("cgroup/memory.current", f"{4 << 30}\n")
        check(1, 4 << 20)
        self.put("proc/meminfo", "MemAvailable: 1048576 kB\n")
        check(1, 1048576)
        self.put("proc/meminfo", "unknown\n")
        check(1, 0)
        self.put("proc/meminfo", "MemAvailable: 67108864 kB\n")
        self.put("cgroup/memory.current", f"{9 << 30}\n")
        check(1, 0)
        self.put("cgroup/memory.max", "garbage\n")
        check(1, 0)
        for value in ("0::/../../outside", "2:memory:/legacy"):
            self.put("proc/self/cgroup", value + "\n")
            check(1, 0)


if __name__ == "__main__":
    unittest.main()
