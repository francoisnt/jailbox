from pathlib import Path
import sys
import unittest
import os
import re
import signal
import subprocess
from unittest.mock import patch, call

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from tool_case import Tools, ROOT
from stages import Pool, Stage, capture

LIB = ROOT / "tests/lib"
CLEAR = b"\r\033[2K"
STAMP = rb"(?m)^\[\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ\] "


class Logging(Tools):
    def shell(self, script, *args, data=b"", status=0, **env):
        return self.command(
            "bash",
            "-euc",
            'source "$1"; shift; ' + script,
            "bash",
            LIB / "logging.sh",
            *args,
            data=data,
            status=status,
            env=env,
        ).stdout

    def test_stream(self):
        data = b"  one\\two\n\nlast"
        output = self.shell("test_timestamp_stream", data=data, TZ="Pacific/Honolulu")
        self.assertEqual(len(re.findall(STAMP, output)), 3)
        self.assertEqual(re.sub(STAMP, b"", output), data + b"\n")
        replay = (
            b"[2000-01-02T03:04:05Z] old output\n      [2000-01-02T03:04:06Z] indented output\n"
        )
        self.assertEqual(self.shell("test_timestamp_stream", data=replay), replay)
        entry = ROOT / "tests/fixtures/logging/entrypoint.sh"
        result = self.command(
            "bash",
            entry,
            ROOT,
            status=1,
            data=b"caller input\n",
            env={"JAILBOX_TEST_LOG_ACTIVE": "false", "JAILBOX_TEST_LOG_SCRIPT": ""},
        )
        self.assertEqual(re.sub(STAMP, b"", result.stdout), b"caller input\ncleanup\n")

    def test_capture(self):
        log = self.root / "output"
        status = capture(
            log,
            sys.executable,
            "-c",
            "import sys; print('stdout',flush=True); print('stderr',file=sys.stderr); sys.exit(37)",
        )
        self.assertEqual(status, 37)
        self.assertEqual(re.sub(STAMP, b"", log.read_bytes()), b"stdout\nstderr\n")
        pid = self.root / "pid"
        try:
            self.command(
                sys.executable,
                "-c",
                "import sys; sys.path.insert(0,sys.argv[1]); from stages import capture; from pathlib import Path; sys.exit(capture(Path(sys.argv[2]),*sys.argv[3:]))",
                LIB,
                log,
                "bash",
                ROOT / "tests/fixtures/logging/detach.sh",
                pid,
                timeout=5,
            )
            os.kill(int(pid.read_text()), 0)
            self.assertEqual(re.sub(STAMP, b"", log.read_bytes()), b"command finished\n")
        finally:
            if pid.exists():
                os.kill(int(pid.read_text()), signal.SIGTERM)

    def test_display(self):
        def display(data, width=None):
            return self.shell(
                'test_display_stream "$@"', *([str(width)] if width else []), data=data
            )

        for summary in (
            b"Lifecycle: 2/2 cases completed",
            b"ShellCheck passed",
            b"ShellCheck failed",
            b"ShellCheck interrupted",
        ):
            first = b"[2000-01-02T03:04:05Z] "
            second = b"[2000-01-02T03:04:06Z] "
            third = b"[2000-01-02T03:04:07Z] "
            data = (
                first
                + b"Progress: 1/2 completed\n"
                + second
                + b"CASE one\n"
                + third
                + b"Progress: 2/2 completed\nProgress complete: "
                + summary
                + b"\nnext suite\n"
            )
            self.assertEqual(display(data), data.replace(b"Progress complete: ", b""))
            progress = CLEAR + first + b"1/2 completed"
            self.assertEqual(
                display(data, 100),
                progress
                + CLEAR
                + second
                + b"CASE one\n"
                + progress
                + CLEAR
                + third
                + b"2/2 completed"
                + CLEAR
                + summary
                + b"\nnext suite\n",
            )
        count = b"139/511 completed | matrix 0/144 | discovery 9/9 | interruptions 129/345 | targeted 1/13"
        for width in (20, 80, len(count)):
            self.assertEqual(
                display(b"Progress: " + count + b"\nCASE running\n", width),
                CLEAR + count + b"\nCASE running\n",
            )
        self.assertTrue(display(b"Progress: working\n", 80).endswith(b"\n"))
        data = b"Progress: working\nShellCheck passed\nProgress complete: Any summary: finished\nnext suite\n"
        self.assertEqual(
            display(data, 100),
            CLEAR
            + b"working"
            + CLEAR
            + b"ShellCheck passed\n"
            + CLEAR
            + b"working"
            + CLEAR
            + b"Any summary: finished\nnext suite\n",
        )
        complete = self.shell("test_progress_complete")
        self.assertEqual(
            display(b"Progress: working\n" + complete + b"next suite\n", 100),
            CLEAR + b"working" + CLEAR + b"next suite\n",
        )
        result = self.shell(
            r"""{ test_progress_complete; test_progress_complete 'Any summary\n'; } | test_timestamp_stream | test_timestamp_stream | test_display_stream"""
        )
        self.assertEqual(re.sub(STAMP, b"", result), b"Any summary\n")

    def test_phases(self):
        stage = Stage("debian", self.root)
        with patch("time.monotonic", side_effect=[0, 7, 7, 10]):
            with stage.phase("build"):
                pass
            with self.assertRaises(subprocess.CalledProcessError), stage.phase("checks"):
                raise subprocess.CalledProcessError(7, [])
        self.assertEqual((self.root / "debian.phases").read_text(), "build|7|0\nchecks|3|7\n")
        pool = Pool("runtime", "runtime", self.root, ["debian"], limit=1)
        log = self.root / "stage"
        log.write_text(
            "[2000-01-02T03:04:05Z] Phase started: build\n[2000-01-02T03:04:06Z] noisy detail\n[2000-01-02T03:04:07Z] Phase sta"
        )
        with log.open("rb") as reader, patch.object(pool.results.log, "line") as emit:
            pool.readers["debian"] = reader
            pool.drain("debian")
            self.assertEqual(emit.call_count, 1)
            with log.open("a") as f:
                f.write("rted: checks\n")
            pool.drain("debian")
            pool.drain("debian")
            self.assertEqual(
                emit.call_args_list,
                [
                    call(b"[2000-01-02T03:04:05Z] RUN   runtime/debian/build"),
                    call(b"[2000-01-02T03:04:07Z] RUN   runtime/debian/checks"),
                ],
            )

    def test_ci(self):
        detail = self.root / "detail"
        detail.write_bytes(self.shell("test_timestamp_stream", data=b"::error::diagnostic\n"))
        output = self.shell(
            'test_log_group "$1" "$2" | JAILBOX_TEST_FORMAT_COMMANDS=true test_timestamp_stream',
            "suite%\nbreak",
            detail,
            GITHUB_ACTIONS="true",
        )
        self.assertEqual(
            re.sub(STAMP, b"", output),
            b"::group::suite%25%0Abreak\n::error::diagnostic\n::endgroup::\n",
        )
        self.assertIn(b"] ::error::diagnostic", output)

    def test_paths(self):
        root = str(self.root / "checkout [*]")
        env = {"JAILBOX_TEST_LOG_ROOT": root}
        data = f"{root}/testlog/run one\nWorking directory: {root}\n'{root}/dist/file' and {root}/src/file:12\n{root}-sibling/file\n".encode()
        expected = f"testlog/run one\nWorking directory: .\n'dist/file' and src/file:12\n{root}-sibling/file\n".encode()
        self.assertEqual(
            re.sub(STAMP, b"", self.shell("test_timestamp_stream", data=data, **env)), expected
        )
        supervisor = [sys.executable, LIB / "run-suite.py"]
        self.assertEqual(
            re.sub(STAMP, b"", self.command(*supervisor, "cat", data=data, env=env).stdout),
            expected,
        )
        script = 'import os,sys; assert sys.argv[1] == os.environ["JAILBOX_TEST_LOG_ROOT"] + "/input"; print(sys.argv[1])'
        self.assertEqual(
            re.sub(
                STAMP,
                b"",
                self.command(
                    *supervisor, sys.executable, "-c", script, root + "/input", env=env
                ).stdout,
            ),
            b"input\n",
        )

    def test_cadence(self):
        for terminal, start, end, status in [
            ("false", -15, 0, 0),
            ("false", 0, 14, 1),
            ("false", 0, 15, 0),
            ("true", 7, 7, 1),
            ("true", 7, 8, 0),
        ]:
            self.shell(
                'test_progress_due "$@"',
                str(start),
                str(end),
                status=status,
                JAILBOX_TEST_PROGRESS_TERMINAL=terminal,
            )


if __name__ == "__main__":
    unittest.main()
