from pathlib import Path
import sys
import unittest
import os
import subprocess
import tarfile
import io
from unittest.mock import patch, Mock, call

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from cli_fixture import prepare
from workspace import CORE
from editor.fixture import Fixture
from editor.cache import Cache
from editor.session import until
from editor import smoke


class Sessions(Fixture):
    def test_close_failure(self):
        for failure in (1, 2):
            events = []
            case = Mock(timeout=1)

            def close():
                events.append("close")
                if events.count("close") == failure:
                    raise RuntimeError("close failed")

            case.close.side_effect = close
            case.install.side_effect = lambda: events.append("install")
            case.activate.side_effect = lambda: events.append("open")
            case.diagnostics.side_effect = lambda: events.append("diagnostics")
            case.cleanup.side_effect = lambda: events.append("cleanup")
            with (
                patch.object(smoke, "Editor", return_value=case),
                self.assertRaisesRegex(RuntimeError, "close failed"),
            ):
                smoke.exercise(self.stage, "codium", "1", "1")
            self.assertEqual(
                events,
                (["close", "install", "open"] if failure == 2 else [])
                + ["close", "diagnostics", "close", "cleanup"],
            )

    def test_cancellation_skips_diagnostics_even_when_keeping_failures(self):
        for error in (SystemExit(143), KeyboardInterrupt()):
            case = Mock()
            case.launch.side_effect = error
            with (
                self.subTest(error=error),
                patch.dict(os.environ, JAILBOX_KEEP_FAILED="1"),
                patch.object(smoke, "Editor", return_value=case),
                self.assertRaises(type(error)) as caught,
            ):
                smoke.exercise(self.stage, "codium", "1", "1")
            self.assertIs(caught.exception, error)
            case.diagnostics.assert_not_called()
            self.assertEqual(case.method_calls[-2:], [call.close(), call.cleanup()])

    def test_processes(self):
        for scenario in ("absent", "graceful", "forced", "stuck", "inspection"):
            clock = 0

            def sleep(seconds):
                nonlocal clock
                clock += seconds

            def pids():
                if scenario == "inspection":
                    raise OSError("ps failed")
                if (
                    scenario == "absent"
                    or (scenario == "graceful" and close.called)
                    or (scenario == "forced" and clock >= 4)
                ):
                    return []
                return [101, 102]

            with (
                patch.object(self.case, "pids", pids),
                patch("time.monotonic", lambda: clock),
                patch("time.sleep", sleep),
                patch("subprocess.run") as close,
                patch("os.kill") as kill,
            ):
                if scenario in ("inspection", "stuck"):
                    with self.assertRaises(OSError):
                        self.case.close()
                else:
                    self.case.close()
                self.assertEqual(close.called, scenario not in ("absent", "inspection"))
                self.assertEqual(kill.call_count, 2 if scenario in ("forced", "stuck") else 0)
                self.assertEqual(clock, {"forced": 4, "stuck": 12}.get(scenario, 0))

    def test_connections(self):
        baseline = {b"a", b"b"}
        with (
            patch("time.sleep"),
            patch("time.monotonic", side_effect=range(1000)),
            patch("subprocess.run") as run,
        ):
            for records in (b"a\nb", b"b", b""):
                run.return_value = subprocess.CompletedProcess([], 0, records)
                with self.assertRaises(TimeoutError):
                    self.case.ready(baseline, 3)
            run.return_value = subprocess.CompletedProcess([], 0, b"c")
            self.case.ready(baseline, 3)
            self.case.ready(timeout=3)
            for result in (
                subprocess.CompletedProcess([], 1, b"partial"),
                subprocess.CompletedProcess([], 0, b""),
            ):
                run.return_value = result
                with self.assertRaises(TimeoutError):
                    until(self.case.connections, 4)
            run.side_effect = [
                subprocess.CompletedProcess([], 1, b"partial"),
                subprocess.CompletedProcess([], 0, b"new"),
            ]
            self.assertEqual(until(self.case.connections, 4), {b"new"})

    def test_cache(self):
        cache = Cache("codium", "1", "commit", "amd64")
        cache.prune()
        path = cache.archive("egress")
        self.assertEqual(path, cache.archive("fedora"))
        self.assertNotEqual(path, cache.archive("alpine"))
        calls = []

        def capture(*args, stdout):
            with tarfile.open(fileobj=stdout, mode="w:gz") as archive:
                archive.addfile(tarfile.TarInfo("commit/bin/codium-server"), io.BytesIO())
            return subprocess.CompletedProcess([], calls.pop())

        calls.extend([0, 1])
        with (
            patch("subprocess.run", side_effect=capture),
            patch.object(Cache, "valid", lambda _, p: p.exists()),
        ):
            cache.capture(self.case)
            self.assertFalse(path.exists())
            cache.capture(self.case)
        self.assertTrue(cache.valid(path))
        self.assertEqual(path.stat().st_mode & 0o777, 0o600)
        self.assertEqual(path.stat().st_uid, os.getuid())
        case = self.case
        case.env.update(prepare(self.logs, case.root))
        case.state = Path(case.env["CONVERGENCE_GENERATION"]).parent
        with patch.object(case, "run") as run:
            run.side_effect = [None, subprocess.CalledProcessError(1, []), None]
            self.assertFalse(cache.seed(case))
            run.assert_called_with("podman", "volume", "rm", "-f", case.home)
        self.assertFalse(case.state.exists())

        # Use the real project check and the portable Podman volume fixture.
        # Only the container extracting the archive needs a stand-in.
        before = len(self.stage.ledger.read_text())
        run_command = case.run

        def seed_command(*args, **kwargs):
            if args[:2] != ("podman", "run"):
                return run_command(*args, **kwargs)

        with patch.object(case, "run", side_effect=seed_command) as run:
            self.assertTrue(cache.seed(case))
            self.assertIn(f"{os.getuid()}:{os.getgid()}", run.call_args.args)
            self.assertIn("container " + case.ctr + "-seed", self.stage.ledger.read_text()[before:])
        self.assertTrue(case.run(CORE, "project-check").startswith("ok "))
        (case.state / "project-identity").unlink()
        result = subprocess.run(
            [CORE, "project-check"], cwd=case.root, env=case.env, input=b"", capture_output=True
        )
        self.assertEqual(result.returncode, 1)
        self.assertIn(b"Cannot verify the original project directory", result.stderr)


if __name__ == "__main__":
    unittest.main()
