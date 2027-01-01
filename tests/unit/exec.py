from pathlib import Path
import sys
import unittest
from base64 import b64encode
from concurrent.futures import ThreadPoolExecutor
import shutil
import signal
import subprocess
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine


ARGUMENTS = (
    b"",
    b" ",
    b'"quotes"',
    b"'",
    b"*",
    b"a\nb\n",
    b"\xff\xfe",
    b"--config",
    b"--help",
    b"--",
    b"$(touch forbidden)",
    b"; exit 99",
)


class Exec(Machine):
    def setUp(self):
        super().setUp()
        self.tmp = self.root / "tmp"
        self.tmp.mkdir(mode=0o700)
        self.addCleanup(lambda: self.assertFalse(any(self.tmp.rglob("*"))))
        self.env.update(
            CONVERGENCE_REAL_SLEEP=shutil.which("sleep"),
            CONVERGENCE_DRAIN_STDIN="true",
            TMPDIR=str(self.tmp),
            JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com",
        )

    def decode(self, *frames, project=None, version="dev", **kwargs):
        decoder = self.env["CONVERGENCE_CONTAINER_PROGRAM"]
        return self.command(decoder, version, "exec", project or self.engine, *frames, **kwargs)

    def test_literal_arguments_and_binary_stdin(self):
        self.launch("up")
        expected = b"\0".join(ARGUMENTS) + b"\0"
        self.assertEqual(self.launch("exec", "--", "printf", r"%s\0", *ARGUMENTS).stdout, expected)
        binary = b"binary\0stdin\xff\n"
        self.assertEqual(self.launch("exec", "cat", data=binary).stdout, binary)

    def test_inherited_umask(self):
        self.launch("up")
        self.assertEqual(
            self.launch("exec", "bash", "-c", "umask").stdout,
            self.command("bash", "-c", "umask").stdout,
        )

    def test_exit_status_and_signal(self):
        self.launch("up")
        for status in (0, 1, 42, 126, 127, 130, 255):
            self.launch("exec", "bash", "-c", 'exit "$1"', "bash", str(status), status=status)
        self.launch("exec", "bash", "-c", 'kill -s PIPE "$$"; exit 42', status=-signal.SIGPIPE)
        self.launch("exec", "bash", "-c", "exit 42", status=42)

    def test_missing_command(self):
        self.launch("up")
        self.launch("exec", "-c", "true", status=127)
        for args in ([], ["--"], [""]):
            self.launch("exec", *args, status=2)

    def test_invalid_frames(self):
        for frame in (
            "",
            "!",
            "Y2F0",
            "Y2F0AA",
            "Y2F0AA==junk",
            "AA==",
            b64encode(b"printf\0should-not-run"),
        ):
            self.decode(frame, status=None)
            self.assertFalse(any(self.tmp.rglob("*")))
        self.decode("Y2F0AA==", "Y2F0AA==", status=None)

    def test_argument_size_limit(self):
        self.launch("up")
        # Base64 encodes three bytes per four characters. Include both NULs.
        limit = 49152
        large = b" " * (limit // 4 * 3 - len(b"true\0\0"))
        self.launch("exec", "true", large)
        error = self.launch("exec", "true", large + b"x", status=None).stderr
        self.assertIn(b"Error: argument list too long for jailbox exec", error.splitlines())
        frame = b64encode(b"true\0" + large + b"\0")
        self.assertEqual(len(frame), limit)
        self.decode(frame)
        error = self.decode(b64encode(b"true\0" + large + b"x\0"), status=None).stderr
        self.assertIn(b"Error: invalid jailbox exec frame", error.splitlines())

    def test_interrupt_reaches_ssh(self):
        self.launch("up")
        marker = self.root / "ssh-pid"
        with subprocess.Popen(
            [self.core, "exec", "true"],
            cwd=self.project,
            env=dict(self.env, CONVERGENCE_EXEC_WAIT=str(marker)),
        ) as child:
            try:
                deadline = time.monotonic() + 10
                while not marker.exists() or not marker.read_text().strip():
                    self.assertIsNone(child.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.05)
                self.assertEqual(int(marker.read_text()), child.pid)
                child.send_signal(signal.SIGINT)
                self.assertIn(child.wait(timeout=10), (-signal.SIGINT, 130))
            finally:
                if child.poll() is None:
                    child.kill()

    def test_interrupted_inspection_status(self):
        tools = self.root / "interrupting-tools"
        tools.mkdir()
        podman = tools / "podman"
        podman.write_text('#!/bin/sh\nkill -s "$TEST_SIGNAL" "$PPID"\nexec sleep 30\n')
        podman.chmod(0o755)
        path = f"{tools}:{self.env['PATH']}"
        for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
            name = sig.name.removeprefix("SIG")
            self.launch("status", status=128 + sig, env={"PATH": path, "TEST_SIGNAL": name})

    def test_concurrent_streams(self):
        self.launch("up")
        before = self.snapshot()
        with ThreadPoolExecutor(2) as pool:
            streams = [b"binary\0stdin\xff\n", b"\0".join(ARGUMENTS) + b"\0"]
            results = list(
                pool.map(lambda data: self.launch("exec", "cat", data=data).stdout, streams)
            )
            self.assertEqual(results, streams)
        self.assertEqual(before, self.snapshot())

    def test_text_script_without_temporary_directory(self):
        script = self.engine / "no-shebang"
        script.write_text('printf "text script executed"\n')
        script.chmod(0o755)
        frame = b64encode(b"./no-shebang\0")
        self.assertEqual(
            self.decode(frame, env={"TMPDIR": str(self.root / "missing-tmpdir")}).stdout,
            b"text script executed",
        )
        self.assertFalse(
            self.decode(frame, project=self.root / "missing-directory", status=None).stdout
        )

    def test_helper_version_mismatch(self):
        stale = self.decode("cHdkAA==", project=self.project, version="9.9.9", status=None)
        self.assertFalse(stale.stdout)
        self.assertIn(b"jailbox helper version mismatch", stale.stderr)


if __name__ == "__main__":
    unittest.main()
