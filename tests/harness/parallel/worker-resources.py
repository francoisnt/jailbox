from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from tool_case import Tools, ROOT


class Resources(Tools):
    def setUp(self):
        super().setUp()
        self.env.pop("JAILBOX_TEST_JOB_LIMIT", None)

    def call(self, *args, status=0, data=b"", **env):
        return (
            self.command(
                "bash",
                "-c",
                '''source "$1" || exit 1
shift
worker_host_resources() { echo '8|8388608'; }
"$@"''',
                "bash",
                ROOT / "scripts/lib/worker-resources.sh",
                *map(str, args),
                status=status,
                data=data,
                env=env,
            )
            .stdout.decode()
            .strip()
        )

    def test_limits(self):
        for cpu, memory, cost, expected in [
            (8, 8388608, 1572864, 5),
            (2, 8388608, 1572864, 2),
            (64, 67108864, 262144, 16),
            (8, 0, 262144, 1),
            (8, 524287, 262144, 1),
        ]:
            self.assertEqual(
                self.call("worker_budget", cpu, memory, 1, cost, 524288, 16), str(expected)
            )
        self.call("worker_budget", "bad", 0, 1, 1, 0, 16, status=None)
        for workload, expected in [("lint", 5), ("portable", 8), ("runtime", 3), ("editor", 1)]:
            self.assertEqual(self.call("worker_tool_budget", workload), str(expected))
        for workload, limit in [("lint", "1"), ("portable", "3")]:
            self.assertEqual(
                self.call("worker_tool_budget", workload, JAILBOX_TEST_JOB_LIMIT=limit), limit
            )
        self.call("worker_tool_budget", "lint", status=None, JAILBOX_TEST_JOB_LIMIT="bad")
        for cpu, memory, expected in [
            (16, 64 << 20, 8),
            (32, 16 << 20, 7),
            (64, 128 << 20, 16),
            (1, 0, 1),
            (8, (5 << 20) - 1, 1),
            (8, 9 << 20, 4),
        ]:
            self.assertEqual(self.call("lifecycle_worker_budget", cpu, memory), str(expected))

    def test_macos(self):
        data = b"""Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               100.
Pages active:                             999.
Pages inactive:                           200.
Pages speculative:                         10.
"""
        self.assertEqual(self.call("worker_macos_memory", data=data), "4960")
        self.assertEqual(self.call("worker_macos_memory", data=b"unknown\n"), "0")

    def test_linux(self):
        def check(expected, cpu=16):
            self.assertEqual(
                self.call(
                    "worker_linux_resources", self.project / "proc", self.project / "cgroup", cpu
                ),
                expected,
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
        check(f"6|{10 << 20}")
        check(f"2|{10 << 20}", 2)
        self.put("cgroup/cpu.max", "150000 100000\n")
        self.put("cgroup/memory.max", f"{8 << 30}\n")
        self.put("cgroup/memory.current", f"{4 << 30}\n")
        check(f"1|{4 << 20}")
        self.put("proc/meminfo", "MemAvailable: 1048576 kB\n")
        check("1|1048576")
        self.put("proc/meminfo", "unknown\n")
        check("1|0")
        self.put("proc/meminfo", "MemAvailable: 67108864 kB\n")
        self.put("cgroup/memory.current", f"{9 << 30}\n")
        check("1|0")
        self.put("cgroup/memory.max", "garbage\n")
        check("1|0")
        for value in ("0::/../../outside", "2:memory:/legacy"):
            self.put("proc/self/cgroup", value + "\n")
            check("1|0")


if __name__ == "__main__":
    unittest.main()
