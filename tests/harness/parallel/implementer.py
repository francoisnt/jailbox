#!/usr/bin/env python3
"""Exercise implementation turn recovery in an isolated checkout."""

import fcntl
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time
import unittest

ROOT = Path(__file__).resolve().parents[3]
HELPER = ROOT / ".agents/skills/implement/run-implementer.py"


class Turns(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        codex = self.root / "codex"
        shutil.copyfile(ROOT / "tests/fixtures/implementer.py", codex)
        codex.chmod(0o700)
        self.env = dict(os.environ, PATH=f"{self.root}:{os.environ['PATH']}")
        self.cmd = [sys.executable, HELPER, "1.2"]
        self.run_dir = self.root / "testlog/implement-1.2"
        self.prompt = self.run_dir / "prompt.md"
        self.first = self.run_dir / "turn-1"
        self.call("init")

    def call(self, action, expected=0):
        result = subprocess.run(
            [*self.cmd, action], cwd=self.root, env=self.env, capture_output=True, timeout=10
        )
        self.assertEqual(result.returncode, expected, result)
        return result.stdout

    def test_preserve_turn_and_resume_original_thread(self):
        self.assertEqual(self.run_dir.stat().st_mode & 0o777, 0o700)
        (self.run_dir / "model").write_text("saved-model\n")
        message = "line one\nPROMPT\n$literal\n"
        self.prompt.write_text(message)
        self.call("run")
        self.assertEqual(self.first.stat().st_mode & 0o777, 0o700)
        self.call("status")
        self.prompt.write_text("follow-up")
        self.call("run")
        args, text = json.loads((self.first / "reply.md").read_text())
        self.assertEqual(text, message)
        self.assertEqual(args[:3], ["exec", "--model", "saved-model"])
        args, text = json.loads((self.run_dir / "turn-2/reply.md").read_text())
        self.assertEqual(text, "follow-up")
        self.assertEqual(
            args[:5],
            ["exec", "resume", "11111111-2222-3333-4444-555555555555", "--model", "saved-model"],
        )

    def test_missing_cli_preserves_prompt(self):
        self.prompt.write_text("start")
        path = self.env["PATH"]
        self.env["PATH"] = str(self.root / "missing")
        self.call("run", 1)
        self.assertFalse(self.first.exists())
        self.assertEqual(self.prompt.read_text(), "start")
        self.env["PATH"] = path
        self.call("run")

    def test_exec_failure_preserves_attempt_and_allows_retry(self):
        codex = self.root / "codex"
        original = codex.read_bytes()
        codex.write_text("#!/missing-interpreter\n")
        self.prompt.write_text("start")
        self.call("run", 1)
        self.call("status", 1)
        codex.write_bytes(original)
        self.prompt.write_text("retry")
        self.call("run")
        self.assertEqual((self.first / "prompt.md").read_text(), "start")
        self.assertTrue((self.run_dir / "turn-2/reply.md").exists())

    def test_retry_before_first_thread_and_preserve_real_exit(self):
        self.prompt.write_text("startup failure")
        self.call("run", 3)
        self.assertIn(b"exit status 2", self.call("status", 3))
        self.assertEqual((self.first / "status").read_text(), "2\n")
        self.prompt.write_text("retry")
        self.call("run")
        self.prompt.write_text("follow-up")
        self.call("run")
        for n, expected in [(2, "--model"), (3, "resume")]:
            args, _ = json.loads((self.run_dir / f"turn-{n}/reply.md").read_text())
            self.assertEqual(args[1], expected)
        with (self.run_dir / "lock").open() as lock:
            fcntl.flock(lock, fcntl.LOCK_SH)
            self.call("status")

    def test_unknown_thread_does_not_restart(self):
        self.first.mkdir(mode=0o700)
        (self.first / "events.jsonl").touch()
        self.prompt.write_text("continue")
        self.call("run", 1)
        self.assertFalse((self.run_dir / "turn-2").exists())

    def test_failed_and_missing_replies(self):
        self.prompt.write_text("fail")
        self.call("run", 3)
        self.assertTrue((self.first / "reply.md").exists())
        self.assertIn(b"exit status 17", self.call("status", 3))
        self.prompt.write_text("empty")
        self.call("run", 5)
        self.call("status", 5)

    def test_live_and_interrupted_turn(self):
        self.prompt.write_text("wait")
        with subprocess.Popen([*self.cmd, "run"], cwd=self.root, env=self.env) as supervisor:
            try:
                deadline = time.monotonic() + 5
                while not (self.first / "reply.md").exists():
                    self.assertIsNone(supervisor.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                self.call("status", 2)
                supervisor.kill()
                supervisor.wait(timeout=5)
                self.prompt.write_text("continue")
                self.call("run", 2)
            finally:
                (self.root / "release").touch()
        deadline = time.monotonic() + 5
        while True:
            check = subprocess.run(
                [*self.cmd, "status"], cwd=self.root, env=self.env, capture_output=True, timeout=10
            )
            if check.returncode != 2:
                break
            self.assertLess(time.monotonic(), deadline)
        self.assertEqual(check.returncode, 4)
        self.assertIn(b"interrupted", check.stdout)
        self.call("run")
        self.call("status")


if __name__ == "__main__":
    unittest.main()
