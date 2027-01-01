from pathlib import Path
import sys
import unittest
from unittest.mock import patch, Mock
import tempfile

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from lifecycle import contracts as c, faults, worker, coverage
from lifecycle.catalog import catalog, declarations, fixed, history, ordered, shard_jobs, Fault
from lifecycle.targeted import reports_state
from traces import trace


class Matrix(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.commands = declarations()
        cls.jobs = catalog(cls.commands)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)
        self.f = worker.Worker(self.root, self.root, self.root / "ledger")

    def test_declarations(self):
        for mapping in (c.CONTRACTS, c.SCENARIOS):
            with patch.dict(mapping):
                del mapping["up"]
                with self.assertRaises(ValueError):
                    catalog(self.commands)
            with patch.dict(mapping, sample=mapping["stop"]):
                with self.assertRaises(ValueError):
                    catalog(self.commands)
        more = [*self.commands, "sample"]
        with self.assertRaises(ValueError):
            catalog(more)
        with patch.dict(c.CONTRACTS, sample="stop"):
            with self.assertRaises(ValueError):
                catalog(more)
            with patch.dict(c.SCENARIOS, sample=("false", "true")):
                jobs = catalog(more)
                self.assertIn("absent.sample", fixed(jobs))
                self.assertIn("fault.sample.true", [j.key for j in jobs])
        for mapping, invalid in (
            (c.CONTRACTS, ({"up": "unknown"},)),
            (c.SCENARIOS, ({"up": x} for x in [(), ("false", "false"), ("unsupported",)])),
            (
                c.PIECES,
                ({"up.missing": 2}, {"up.false": 1}, {"up.false": 10}, {"unknown.false": 2}),
            ),
            (
                c.COVERED_BY,
                (
                    {"up.missing": "up.none"},
                    {"stop.true": "stop.missing"},
                    {"stop.true": "up.resume"},
                    {"stop.true": "--clean.true", "--clean.true": "stop.true"},
                ),
            ),
            (
                c.REPRESENTATIVES,
                (
                    {"ssh-mode": "ssh-fifo"},
                    {"ssh-fifo": "absent", "absent": "absent"},
                    {"unknown": "ssh-mode"},
                ),
            ),
        ):
            for change in invalid:
                with patch.dict(mapping, change), self.assertRaises(ValueError):
                    catalog(self.commands)
        for command in [*self.commands, "unmapped"]:
            with self.assertRaises(ValueError):
                faults.baseline(None, c.CONTRACTS.get(command), "unsupported")

    def test_rows(self):
        self.assertEqual(len(c.ROWS), 48)
        for row in c.ROWS:
            self.assertIn(row.mode, ("plain", "egress"))
            self.assertIn(row.requested, ("true", "false"))
            self.assertIn(row.policy, "none legacy false true empty corrupt newline".split())
            self.assertIn(row.up, ("success", "refuse"))
            self.assertIn(row.status, ("absent", "running", "stopped"))
            self.assertIn(row.attachment, ("allow", "refuse"))
            self.assertIn(row.recovery, ("none", "stop", "reset"))
            self.assertIn(row.retained, ("new", "keep", "delete"))
            self.assertIn(row.stopped, ("absent", "stopped"))
            if row.attachment == "allow":
                self.assertEqual((row.status, row.up), ("running", "success"))
            if row.recovery == "reset":
                self.assertEqual(row.retained, "delete")
        cases = fixed(self.jobs)
        self.assertEqual(len(cases), len(set(cases)))
        self.assertCountEqual(
            [k for k in cases if k.startswith("ssh-") and not k.endswith(".up")],
            [
                f"ssh-{d}.{cmd}"
                for d in "missing symlink directory fifo parent-mode".split()
                for cmd in ("stop", "reset", "--clean")
            ],
        )
        for row in c.ROWS:
            self.assertIn(row.key + ".up", cases)
        for name in ("hold", "direct", "lifecycle"):
            self.assertIn("reconnect." + name, cases)
        benchmark = [
            row.key + "." + cmd for row in c.ROWS for cmd in self.commands if cmd != "reset"
        ]
        for size, count in ((50, 17), (150, 49)):
            sample = catalog(self.commands, size)
            self.assertEqual(len(sample), count)
            self.assertEqual(
                fixed(sample),
                (
                    benchmark
                    + [
                        k
                        for k in cases
                        if k.startswith("home-inspection.") and not k.endswith(".reset")
                    ]
                )[:size],
            )
        self.assertEqual(len(set(benchmark) - set(cases)), 14)
        with (
            patch.object(c, "ROWS", c.ROWS[:1]),
            patch.dict(c.REPRESENTATIVES, clear=True),
            patch("lifecycle.catalog.ROWS", c.ROWS),
        ):
            for size in (50, 150):
                with self.assertRaises(ValueError):
                    catalog(self.commands, size)

    def test_shards(self):
        jobs = self.jobs
        self.assertEqual(len({j.key for j in jobs}), len(jobs))
        self.assertEqual(c.PIECES, {"up.false": 4, "up.none": 4, "stop.false": 2})
        for times in (
            {},
            history(ROOT / "tests/lib/lifecycle/timings"),
            {j.key: i for i, j in enumerate(jobs, 1)},
        ):
            self.assertCountEqual(ordered(jobs, times), jobs)
            for count in (1, 2, 3, 4, 6, 8):
                pieces = [shard_jobs(jobs, times, f"{n + 1}/{count}") for n in range(count)]
                self.assertTrue(all(pieces))
                self.assertCountEqual(sum(pieces, []), jobs)
                self.assertCountEqual(fixed(sum(pieces, [])), fixed(jobs))
        for shard in ("0/2", "3/2", "1/0", "1/100", "x", "1/2/3"):
            with self.assertRaises(ValueError):
                shard_jobs(jobs, {}, shard)
        self.assertEqual(
            ordered(jobs, {j.key: 99 if j.key == "row.absent" else 1 for j in jobs})[0].key,
            "row.absent",
        )
        self.assertTrue(ordered(jobs, {})[0].key.startswith("fault."))
        self.assertEqual(ordered(catalog(self.commands, 150), {})[0].key, "inspection")
        path = self.root / "timings"
        path.write_text("row.absent|$(touch unwanted)\n")
        with self.assertRaises(ValueError):
            history(path)

    def test_floors(self):
        expected = {
            "up": "false none new-ephemeral resume plain-network home-setup git-relay-new git-relay-existing git-relay-repair git-relay-remote-only git-relay-receipt-only git-relay-resume",
            "stop": "false true",
            "reset": "false",
            "--clean": "false true git-relay",
        }
        for cmd, policies in expected.items():
            self.assertEqual(list(c.SCENARIOS[cmd]), policies.split())
            for policy in policies.split():
                events = trace(cmd, policy)
                c.require_trace(cmd, policy, events)
                for i, event in enumerate(events):
                    with (
                        self.subTest(event=event, command=cmd, policy=policy),
                        self.assertRaises(ValueError),
                    ):
                        c.require_trace(
                            cmd, policy, events[:i] + ["resource unrelated"] + events[i + 1 :]
                        )
        events = trace("up", "false")
        c.require_trace("up", "false", events + ["resource additional-state"])
        events[events.index("resource development-container")] = "resource proxy-container"
        with self.assertRaises(ValueError):
            c.require_trace("up", "false", events)
        job = next(j for j in self.jobs if j.key == "fault.up.false.p1")
        log = self.root / "log"
        log.mkdir()
        self.f.log = log
        (self.root / "expected-fixed").write_text(job.discovery + "\n")
        with (
            patch.object(faults, "baseline"),
            patch.object(faults, "traced", return_value=(Mock(returncode=0, stdout=""), events)),
            self.assertRaisesRegex(ValueError, "Missing fault coverage"),
        ):
            self.f.execute(job)
        self.assertFalse((log / "expected-faults").exists() or (log / "cases").exists())

    def test_points(self):
        for cmd, policy, events, points in [
            (
                "up",
                "resume",
                [
                    "state-directories",
                    "proxy-start",
                    "development-start",
                ],
                [2, 3],
            ),
            ("up", "plain-network", ["plain-network", "internal-network"], [1]),
            (
                "up",
                "none",
                ["internal-network", "ssh-allocation", "ssh-server-directory"],
                [1, 2, 3],
            ),
            (
                "up",
                "new-ephemeral",
                [
                    "proxy-container",
                    "home-creation-and-ownership",
                    "development-container",
                    "ssh-client-key",
                    "launch-readiness",
                ],
                [2, 3, 5],
            ),
            *(
                (
                    cmd,
                    p,
                    [
                        "remove container jailbox-project-abcdef012345",
                        "remove volume x-home",
                        "ssh-removal",
                        "portal-removal",
                        "state-removal",
                        "setup-record-removal",
                    ],
                    points,
                )
                for cmd, p, points in (
                    ("stop", "true", [2, 3]),
                    ("reset", "false", [2, 3, 6]),
                    ("--clean", "true", [2]),
                )
            ),
            ("--clean", "false", [x[9:] for x in trace("--clean", "false")], [7, 8, 9, 10, 11, 12]),
            ("stop", "false", [x[9:] for x in trace("stop", "false")], range(1, 8)),
        ]:
            events = ["resource " + e for e in events]
            job = Fault(cmd, policy)
            expected = [
                f"interrupt.{cmd}.{policy}.{n}.{fault}"
                for n in points
                for fault in ("before", "after", "barrier")
            ]
            self.assertEqual([k for k, _, _ in job.interruptions(events)], expected)
            for count in (2, 3):
                pieces = [
                    list(Fault(cmd, policy, i, count).interruptions(events))
                    for i in range(1, count + 1)
                ]
                self.assertEqual(sum(pieces, []), list(job.interruptions(events)))
                self.assertLessEqual(max(map(len, pieces)) - min(map(len, pieces)), 3)
        for piece in (("0", "2"), ("3", "2"), ("1", "0"), ("x", "2")):
            with self.assertRaises(ValueError):
                list(Fault("up", "none", *map(int, piece)).interruptions(events))
        for policy in ("git-relay-new", "git-relay-repair", "git-relay-existing"):
            self.assertTrue(c.applies("up", policy, "resource sandbox-local-remote-configuration"))
        with self.assertRaises(AssertionError):
            faults.same_event(
                ["resource stop jailbox-project-abcdef012345"],
                1,
                "resource stop jailbox-project-def",
            )

    def test_focused(self):
        events = trace("stop", "false")
        clean = trace("--clean", "false")
        coverage.focused({"stop.false": events, "--clean.false": clean, "--clean.true": clean})
        for changed in (events + ["new"], events[::-1], events * 2):
            with self.assertRaises(ValueError):
                coverage.focused({"stop.true": changed, "stop.false": events})
        coverage.focused({"stop.true": events, "stop.false": events})
        with patch.dict(c.COVERED_BY):
            del c.COVERED_BY["stop.true"]
            with self.assertRaises(ValueError):
                coverage.focused({"stop.true": events, "stop.false": events})

    def test_port(self):
        f = self.f
        f.construct = Mock()
        faults.baseline(f, "launch", "false")
        self.assertFalse(f.state.exists())
        f.state.mkdir(parents=True)
        f.port.write_text("65535\n")
        faults.baseline(f, "launch", "resume")
        self.assertEqual(f.port.read_text(), "65534\n")
        f.podman = Mock(return_value="127.0.0.1:61357")
        event = "resource store-ssh-port"
        message = "Warning: could not store local SSH port"
        faults.port_record(f, event, "before", Mock(returncode=0, stdout=message), "65534")
        faults.port_record(f, "network", "barrier", Mock(returncode=137, stdout=message), "65534")
        f.port.unlink()
        faults.port_record(f, "network", "before", Mock(returncode=125, stdout=message), "")
        with self.assertRaisesRegex(AssertionError, "did not store its published SSH port"):
            faults.port_record(f, "network", "before", Mock(returncode=0, stdout=message), "")
        f.port.write_text("61357\n")
        faults.port_record(f, event, "after", Mock(returncode=0, stdout=message), "65534")
        message = ""
        faults.port_record(f, event, "barrier", Mock(returncode=137, stdout=message), "65534")
        faults.port_record(f, "network", "before", Mock(returncode=0, stdout=message), "")
        with self.assertRaises(AssertionError):
            faults.port_record(f, "network", "barrier", Mock(returncode=137, stdout=message), "")

    def test_inventory(self):
        f = self.f
        f.defaults()
        f.exists = lambda kind, name: kind == "volume" and name == f.volume
        self.assertEqual(faults.inventory(f, False, ""), "stopped")
        f.generation.mkdir(parents=True)
        (f.generation / "container-id").write_text("fixture-id")
        (f.generation / "ssh_config").touch()
        f.exists = lambda kind, name: name == f.dev
        f.podman = Mock(return_value="true fixture-id")
        f.ssh = Mock(return_value=Mock(returncode=0, stdout=b"expected"))
        self.assertEqual(faults.attachment(f, "fixture-id"), "refuse")
        with patch.object(faults, "observe") as observe:
            faults.observe_fault(f, "phase")
            f.podman.assert_called_once()
            observe.assert_called_once_with(f, "phase", "running", "refuse", "full")
            observe.reset_mock()
            f.podman.side_effect = RuntimeError("inspect failed")
            with self.assertRaisesRegex(RuntimeError, "inspect failed"):
                faults.observe_fault(f, "phase")
            observe.assert_not_called()
        for mode in ("hold", "direct"):
            f.configure(GIT_RELAY=mode)
            self.assertEqual(faults.attachment(f, "fixture-id"), "refuse")
        f.run = Mock(return_value=Mock(returncode=0, stdout=b"challenge expected"))
        self.assertEqual(faults.attachment(f, "fixture-id", True), "allow")
        f.ssh.return_value.stdout = b"wrong"
        with patch("time.sleep"):
            self.assertEqual(faults.attachment(f, "fixture-id", True), "refuse")
        self.assertTrue(reports_state("fixture-dev remains running", "fixture-dev", "running"))
        self.assertFalse(
            reports_state(
                "fixture-dev: stopped\nfixture-dev-proxy: running", "fixture-dev", "running"
            )
        )


if __name__ == "__main__":
    unittest.main()
