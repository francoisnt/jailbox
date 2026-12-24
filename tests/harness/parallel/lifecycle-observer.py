from pathlib import Path
import sys
import unittest
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle import observe as o
from lifecycle.contracts import CONTRACTS, ROWS


class Observations(Observer):
    def test_observation(self):
        f = self.f
        f.run = Mock()
        stable = Mock(return_value=b"stable")
        with (
            patch.object(o, "snapshot", stable),
            patch.object(o, "images", stable),
            patch.object(o, "shell") as shell,
            patch.object(o, "proxy_environment"),
        ):

            def run(*args, **options):
                if args[1] == "status":
                    return self.status
                self.assertEqual(f.env["LIFECYCLE_READONLY"], "true")
                return Mock(returncode=0, stderr=b"", stdout=options["input"] or o.connection(f))

            f.run.side_effect = run
            for expected in ("absent", "stopped", "running"):
                self.status = Mock(returncode=0, stderr=b"", stdout=(expected + "\n").encode())
                for phase in ("initial", "recovered"):
                    o.observe(f, phase, expected, "allow", row="missing-proxy", command="up")
                    self.assertTrue((f.case / f"{phase}.status.stdout").exists())
            self.assertEqual(stable.call_count, 24)
            for bad in (b"absent", b"absent\n\n", b"running\n", b"progress\nabsent\n", b""):
                self.status.stdout = bad
                with self.assertRaises(AssertionError):
                    o.observe(f, "initial", "absent", "refuse")
            self.status.stdout = b"absent\n"
            self.status.returncode = 125
            with self.assertRaises(AssertionError):
                o.observe(f, "initial", "absent", "refuse")
            self.status.returncode = 0
            for name in ("snapshot", "images"):
                for changes in ([b"before", b"after"], [ValueError]):
                    with (
                        patch.object(o, name, side_effect=changes),
                        self.assertRaises((ValueError, AssertionError)),
                    ):
                        o.observe(
                            f, "initial", "absent", "allow", row="missing-proxy", command="up"
                        )
            self.assertEqual(len((f.log / "observations").read_text().splitlines()), 6)
            stable.reset_mock()
            shell.reset_mock()
            f.case = self.root / "interrupt.up.false.1.before"
            f.case.mkdir()
            for _ in range(100):
                for phase, status in (("interrupted", "stopped"), ("recovered", "running")):
                    self.status.stdout = (status + "\n").encode()
                    f.run.reset_mock()
                    o.observe(f, phase, status, "allow", "readiness")
                    self.assertEqual(
                        [x.args[1] for x in f.run.call_args_list], ["status", "connection-info"]
                    )
            stable.assert_not_called()
            shell.assert_not_called()
            for workload in ("unknown", "readiness"):
                with self.assertRaises(AssertionError):
                    o.observe(f, "interrupted", "stopped", "allow", workload)
            self.status.returncode = 125
            with self.assertRaises(AssertionError):
                o.observe(f, "recovered", "running", "allow")
            self.status.returncode = 0
            with (
                patch.object(o, "connection", return_value=b"wrong"),
                patch.object(
                    f.run,
                    "side_effect",
                    [self.status, Mock(stdout=b"bad", stderr=b"", returncode=0)],
                ),
                self.assertRaises(AssertionError),
            ):
                o.observe(f, "interrupted", "running", "allow", "readiness")
            self.assertEqual(len((f.log / "observations").read_text().splitlines()), 206)
            self.assertIn("interrupted|readiness|", (f.log / "observation-times").read_text())
            self.assertIn("initial|full|", (f.log / "observation-times").read_text())

    def test_selection(self):
        phases = {"up": "recovered", "stop": "stopped", "reset": "cleaned", "--clean": "cleaned"}
        self.assertEqual(phases.keys(), CONTRACTS.keys())
        count = sum(
            o.snapshot_required(r.key, cmd, p)
            for r in ROWS
            for cmd, end in phases.items()
            for p in ("initial", end)
        )
        self.assertEqual(count, 21)

    def test_engine(self):
        f = self.f
        for code in (0, 1, 125):
            f.run = Mock(return_value=Mock(returncode=code, stderr=b"engine diagnostic"))
            if code == 125:
                with self.assertRaisesRegex(AssertionError, "exit 125.*engine diagnostic"):
                    f.exists("container", "fixture")
            else:
                self.assertEqual(f.exists("container", "fixture"), not code)


if __name__ == "__main__":
    unittest.main()
