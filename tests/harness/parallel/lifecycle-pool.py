from pathlib import Path
import sys
import unittest
from unittest.mock import patch, Mock
import tempfile

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
import os
import shutil
import signal
import subprocess
import time
from lifecycle import pool, coverage, worker
from lifecycle.catalog import declarations, catalog, fixed, Job
from workers import Cancellation
from traces import trace
from lifecycle.catalog import Fault

FIXTURES = ROOT / "tests/fixtures/lifecycle-pool"


class Pool(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.commands = declarations()
        cls.jobs = catalog(cls.commands)

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        (self.root / "worker.py").symlink_to(FIXTURES / "coordinator.py")
        engine = self.root / "podman"
        engine.write_bytes(
            b"#!"
            + os.fsencode(sys.executable)
            + b" -ISB\n"
            + (FIXTURES / "podman.py").read_bytes().split(b"\n", 1)[1]
        )
        engine.chmod(0o755)
        build = self.root / "build"
        build.write_text('if [[ "$1" == --wrapper-tests ]]; then ln -s "$WRAPPER_TESTS" "$2"; fi\n')
        self.env = dict(
            os.environ,
            PATH=f"{self.root}:{os.environ['PATH']}",
            POOL_BUILD=str(build),
            JAILBOX_TEST_LEDGER_DIR=str(self.root / "ledger"),
            JAILBOX_TEST_RUN_REPOSITORY=str(ROOT),
            JAILBOX_LIFECYCLE_TIMINGS="/dev/null",
            JAILBOX_LIFECYCLE_SHARD="",
            JAILBOX_LIFECYCLE_JOBS="2",
        )
        self.script = [sys.executable, "-I", "-B", FIXTURES / "coordinator.py"]

    def invoke(self, name, *args, fail=False, **settings):
        path = self.root / name
        result = subprocess.run(
            [*self.script, *args],
            env=dict(self.env, JAILBOX_TEST_RUN_DIR=str(path), **settings),
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            timeout=90,
        )
        self.assertEqual(result.returncode == 0, not fail, result.stdout)
        self.assertFalse(list((self.root / "ledger").glob("*.ledger")))
        run = path / "matrix/lifecycle"
        for file in run.glob("worker-*/fixture"):
            self.assertFalse(Path(file.read_text()).exists())
        return run, result.stdout

    def test_usage(self):
        _, out = self.invoke("invalid", "--bad", fail=True)
        self.assertIn(b"usage:", out)
        self.assertNotIn(b"Traceback", out)
        if sys.platform == "linux":
            _, out = self.invoke("image", fail=True, POOL_IMAGE_STATUS="1")
            self.assertIn(b"wrapper-images.py --prepare-only debian", out)
            self.assertNotIn(b"Traceback", out)

    def test_preparation(self):
        for name, settings in (
            ("contract", {"POOL_TEST_MODE": "missing"}),
            ("proxy", {"POOL_TEST_PROXY_BUILD_STATUS": "42"}),
            ("sample", {"JAILBOX_LIFECYCLE_SHARD": "1/2"}),
        ):
            args = ["--sample-50"] if name == "sample" else []
            run, out = self.invoke(name, *args, fail=True, **settings)
            self.assertFalse(run.exists() or (self.root / "ledger").exists(), out)
        run, out = self.invoke("occupied", fail=True, OCCUPIED="200")
        self.assertIn(b"free subnets", out)
        self.assertFalse(list(run.glob("worker-*")))

    def test_membership(self):
        for sample, counts in ((0, (1, 2, 4)), (50, (1, 4, 8)), (150, (1, 4, 8))):
            expected = catalog(self.commands, sample)
            cases = fixed(expected)
            for job in expected:
                if isinstance(job, Fault):
                    cases.extend(k for k, _, _ in job.interruptions(trace(job.command, job.policy)))
            self.assertEqual(len(cases), len(set(cases)))
            for count in counts:
                args = [f"--sample-{sample}"] if sample else []
                run, out = self.invoke(
                    f"run-{sample}-{count}",
                    *args,
                    JAILBOX_LIFECYCLE_JOBS=str(count),
                    JAILBOX_LIFECYCLE_TIMINGS="/no-history" if sample else "/dev/null",
                    OCCUPIED="120" if count == 4 else "0",
                )
                self.assertEqual(b"partial coverage" in out, bool(sample))
                self.assertEqual((run / "completed-cases").read_text().splitlines(), sorted(cases))
                self.assertEqual(
                    (run / "completed-jobs").read_text().splitlines(),
                    sorted(j.key for j in expected),
                )
                summary = (run / ("sample-summary" if sample else "run-summary")).read_text()
                self.assertRegex(
                    summary, rf"^workers={count}\nelapsed_seconds=[0-9]+\nexit_status=0\n$"
                )
                used = set(range(120)) if count == 4 else set()
                for path in run.glob("worker-*/fixture"):
                    name = pool.prefix(Path(path.read_text()) / "project")
                    first = int(name[-12:-4], 16) % 16383 % 200
                    pair = {first, (first + 7) % 200}
                    self.assertTrue(used.isdisjoint(pair))
                    used.update(pair)

    def test_shards(self):
        runs = [
            self.invoke(
                str(n),
                JAILBOX_LIFECYCLE_SHARD=f"{n}/2",
                JAILBOX_LIFECYCLE_TIMINGS=str(pool.HERE / "timings"),
            )[0]
            for n in (1, 2)
        ]
        command = [
            sys.executable,
            "-I",
            "-B",
            ROOT / "tests/ci/check-matrix-coverage.py",
            "2",
            self.root,
        ]
        system = self.root / "go"
        system.write_text("#!/bin/sh\nexit 91\n")
        system.chmod(0o755)
        selected = self.root / "selected"
        selected.mkdir()
        (selected / "go").symlink_to(shutil.which("go"))
        result = subprocess.run(command, env=self.env, capture_output=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn(b"91", result.stderr)
        subprocess.run(
            command, env=dict(self.env, PATH=f"{selected}:{self.env['PATH']}"), check=True
        )
        with patch.object(coverage, "declarations", return_value=self.commands):

            def reject(count="2"):
                with self.assertRaises((ValueError, KeyError, OSError)):
                    coverage.check_shards(count, self.root)

            reject("3")
            # Drop the same job and all its evidence. Only the independent
            # catalog knows this otherwise self-consistent run is incomplete.
            run = next(r for r in runs if "row.absent|" in (r / "catalog").read_text())
            originals = {}
            for file in (
                "catalog",
                "expected-fixed",
                "expected-jobs",
                "completed-jobs",
                "expected-cases",
                "completed-cases",
                "timings",
                "case-timings",
            ):
                path = run / file
                originals[path] = path.read_text()
                coverage.write(
                    path,
                    [
                        line
                        for line in originals[path].splitlines()
                        if not line.startswith(("row.absent", "absent."))
                    ],
                )
            with self.assertRaisesRegex(ValueError, "job catalog"):
                coverage.check_shards("2", self.root)
            for path, data in originals.items():
                path.write_text(data)
            summary = runs[1] / "run-summary"
            original = summary.read_text()
            summary.unlink()
            reject()
            for change in (
                original.replace("2/2", "1/2"),
                original.replace("2/2", "3/2"),
                original.replace("exit_status=0", "exit_status=1"),
            ):
                summary.write_text(change)
                reject()
            summary.write_text(original)
            for file in (
                "catalog",
                "expected-fixed",
                "completed-jobs",
                "completed-cases",
                "case-timings",
            ):
                path = runs[0] / file
                data = path.read_text()
                for change in ("", data.split("\n", 1)[1], data + data):
                    path.write_text(change)
                    reject()
                path.write_text(data)
            for path in (
                runs[0] / "expected-cases",
                runs[0] / "completed-cases",
                runs[0] / "case-timings",
            ):
                lines = path.read_text().splitlines()
                lines.remove(next(k for k in lines if k.startswith("interrupt.")))
                coverage.write(path, lines)
            reject()

    def test_pieces(self):
        runs = [self.invoke(str(n), JAILBOX_LIFECYCLE_SHARD=f"{n}/2")[0] for n in (1, 2)]
        paths = sorted(self.root.glob("*/matrix/lifecycle/worker-*/trace.stop.false.p*/events"))
        self.assertEqual(len(paths), 2)
        for path, digest in zip(paths, ("0123456789ab", "ba9876543210")):
            path.write_text(path.read_text().replace("project-abcdef012345", "project-" + digest))
        coverage.verify(runs, self.jobs, True)
        path = min(paths, key=lambda p: (runs.index(p.parents[2]), p.parent.name))
        original = path.read_text()
        path.unlink()
        with self.assertRaisesRegex(ValueError, "discovery traces"):
            coverage.verify(runs, self.jobs, True)
        path.write_text(original)
        for run in runs:
            duplicate = run / "worker-other" / path.parent.name / "events"
            duplicate.parent.mkdir(parents=True)
            duplicate.write_text(original)
            with self.assertRaisesRegex(ValueError, "discovery traces"):
                coverage.verify(runs, self.jobs, True)
            duplicate.unlink()
        lines = original.splitlines()
        for changed, reason in (
            (lines[::-1], "different operations"),
            (lines[:-1], "Missing fault coverage"),
            (lines + ["extra", "extra"], "expected-cases"),
            ([s.replace("internal", "other") for s in lines], "Missing fault coverage"),
            ([s.replace("stop", "start") for s in lines], "Missing fault coverage"),
            (
                [s.replace("-net-internal", "-other-net-internal") for s in lines],
                "different operations",
            ),
        ):
            coverage.write(path, changed)
            with self.assertRaisesRegex(ValueError, reason):
                coverage.verify(runs, self.jobs, True)

    def test_fail_and_cancel(self):
        run, out = self.invoke("failure", fail=True, POOL_TEST_MODE="fail")
        self.assertIn(b"exit 42", out)
        self.assertIn(b"other workers finish", out)
        self.assertTrue((run / "stop").exists())
        path = self.root / "cancel"
        run = path / "matrix/lifecycle"
        with subprocess.Popen(
            self.script, env=dict(self.env, JAILBOX_TEST_RUN_DIR=str(path), POOL_TEST_MODE="wait")
        ) as proc:
            try:
                deadline = time.monotonic() + 30
                while len(list(run.glob("worker-*/writes"))) < 2:
                    self.assertIsNone(proc.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                proc.send_signal(signal.SIGTERM)
                self.assertNotEqual(proc.wait(timeout=30), 0)
            finally:
                if proc.poll() is None:
                    proc.kill()
        self.assertEqual(len(list(run.glob("worker-*/stopped"))), 2)
        for active in run.glob("worker-*/active"):
            for pid in active.read_text().split():
                with self.assertRaises(ProcessLookupError):
                    os.kill(int(pid), 0)
            self.assertFalse(Path((active.parent / "fixture").read_text()).exists())
        self.assertFalse(list((self.root / "ledger").glob("*.ledger")))
        self.assertIn("exit_status=1", (run / "run-summary").read_text())

    def test_cleanup_failure(self):
        log = Mock()
        with (
            patch.object(pool, "begin", return_value=self.root / "ledger"),
            patch.object(pool, "cleanup", side_effect=OSError("cleanup failed")),
        ):
            with (
                self.assertRaisesRegex(RuntimeError, "worker failed"),
                pool.resources(0, set(), Cancellation(), log),
            ):
                raise RuntimeError("worker failed")
            log.assert_called_once_with("Lifecycle cleanup also failed: cleanup failed")
            with (
                self.assertRaisesRegex(OSError, "cleanup failed"),
                pool.resources(0, set(), Cancellation(), log),
            ):
                pass

    def test_owner(self):
        with patch.dict(os.environ, self.env):
            ledger = pool.begin()
            fixture = self.root / "fixture"
            fixture.mkdir()
            f = worker.Worker(fixture, self.root, ledger)
            f.project.mkdir()
            with f.start(["sleep", "30"]), self.assertRaisesRegex(AssertionError, "active"):
                pool.cleanup(ledger, [fixture])
            self.assertTrue(fixture.exists() and ledger.exists())
            pool.cleanup(ledger, [fixture])
            self.assertFalse(fixture.exists() or ledger.exists())
            f.project.mkdir(parents=True)
            with self.assertRaises(subprocess.SubprocessError):
                f.run("true")
            self.assertFalse(ledger.exists())

    def test_worker_selection(self):
        run = self.root
        for name in ("claims", "done", "worker-1"):
            (run / name).mkdir()
        jobs = catalog(self.commands, 50)
        last = jobs[-1]
        coverage.write(run / "jobs", [last.key])
        coverage.write(run / "expected-fixed", fixed(jobs))
        args = [run / "worker-1", run, run / "owners", run / "core", "50", *self.commands]
        with (
            patch.object(Cancellation, "install"),
            patch.object(worker.Worker, "setup") as setup,
            patch.object(worker, "run_row") as row,
        ):
            worker.main(args)
            setup.assert_called_once_with(run / "core")
            self.assertEqual(
                [call.args[2] for call in row.call_args_list],
                [case.command for case in last.cases],
            )
            self.assertEqual(
                row.call_args.args[3],
                {(case.row.key, case.command) for job in jobs for case in job.cases},
            )
            coverage.write(run / "jobs", ["unknown"])
            with self.assertRaises(KeyError):
                worker.main(args)
            setup.assert_called_once()

    def test_claims(self):
        run = self.root
        for name in ("claims", "done"):
            (run / name).mkdir()
        jobs = [Job(k, ()) for k in ("failed", "halt", "next")]
        with self.assertRaises(RuntimeError):
            worker.queue(run, jobs, Mock(side_effect=RuntimeError), Cancellation())
        worker.queue(run, jobs, lambda job: (run / "stop").touch(), Cancellation())
        self.assertEqual([file.name for file in (run / "done").iterdir()], ["halt"])
        self.assertTrue((run / "claims/failed").is_dir())
        self.assertTrue((run / "claims/next").is_dir())


if __name__ == "__main__":
    unittest.main()
