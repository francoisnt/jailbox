#!/usr/bin/env python3
"""Exercise implementation turn recovery in an isolated checkout."""

import fcntl
import json
import os
import platform
import selectors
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
        (self.root / "python3").symlink_to(sys.executable)
        self.env = dict(os.environ, HOME=str(self.root), PATH=str(self.root))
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

    def test_extension_fallback_and_path_priority(self):
        machine = platform.machine().lower()
        arch = {"arm64": "aarch64", "amd64": "x86_64"}.get(machine, machine)
        target = f"{platform.system().lower()}-{arch}"
        cli = self.root / "codex"
        for editor in (".vscode", ".vscodium-server"):
            with self.subTest(editor=editor):
                extensions = self.root / editor / "extensions"
                old = extensions / "openai.chatgpt-1.9.0/bin" / target / "codex"
                new = extensions / "openai.chatgpt-1.10.0-linux-x64/bin" / target / "codex"
                for binary in (old, new):
                    binary.parent.mkdir(parents=True)
                    binary.write_text("#!/missing-interpreter\n")
                    binary.chmod(0o700)
                self.prompt.write_text("prefer PATH")
                self.call("run")
                cli.replace(new)
                self.prompt.write_text("use newest extension")
                self.call("run")
                new.replace(cli)
                shutil.rmtree(extensions)

    def test_watch_does_not_disclose_event_contents(self):
        self.prompt.write_text("activity")
        self.call("run")
        output = self.call("watch")
        for label in (
            b"Started git diff",
            b"Finished file edit",
            b"Failed command",
            b"Started MCP tool",
            b"Implementer sent an update",
        ):
            self.assertIn(label, output)
        self.assertNotIn(b"PRIVATE", output)
        self.assertIn(b"PRIVATE", (self.first / "events.jsonl").read_bytes())

    def test_replay_shows_safe_paths_and_outcomes(self):
        self.prompt.write_text("start")
        self.call("run")
        source = self.root / "src/example.py"
        source.parent.mkdir()
        source.touch()
        (self.root / "PRIVATE.md").symlink_to(source)
        (self.root / ".PRIVATE.md").touch()
        with (self.first / "events.jsonl").open("a") as events:

            def emit(item):
                print(json.dumps({"type": "item.completed", "item": item}), file=events)

            emit(
                {
                    "type": "file_change",
                    "changes": [
                        {"path": str(source.resolve())},
                        {"path": "../PRIVATE.md"},
                        {"path": ".PRIVATE.md"},
                        {"path": "PRIVATE.md"},
                        {"path": "PRIVATE\x1b.md"},
                        {"path": str(self.first / "prompt.md")},
                    ],
                }
            )
            for command, code in [
                ("bash -lc 'cat src/example.py'", 0),
                ("git diff --stat PRIVATE", 0),
                ("./tests/run dev PRIVATE", 0),
                ("go test PRIVATE", 1),
                ("grep -c 'tests/run dev' PRIVATE", 0),
                ("/bin/bash -lc 'go test -c'", 0),
                ("shellcheck --version", 0),
                ("ruff check --help", 0),
                ("rg PRIVATE", 0),
                ("go test || true", 0),
            ]:
                emit({"type": "command_execution", "command": command, "exit_code": code})
        output = self.call("watch")
        for label in (
            b"Finished file edit src/example.py",
            b"Finished read src/example.py",
            b"Finished git diff --stat",
            b"Passed tests/run dev",
            b"Failed go test",
            b"Finished search (grep)",
            b"Finished go test",
            b"Finished shellcheck",
            b"Finished ruff check",
            b"Finished search (rg)",
        ):
            self.assertIn(b"replayed  " + label, output)
        self.assertNotIn(b"PRIVATE", output)
        self.assertNotIn(b"prompt.md", output)
        self.assertEqual(output.count(b"Passed "), 1)
        self.assertNotIn(str(self.root).encode(), output)

    def test_closing_live_viewer_leaves_worker_running(self):
        self.prompt.write_text("wait")
        with subprocess.Popen(
            [*self.cmd, "run"], cwd=self.root, env=self.env, stdout=subprocess.DEVNULL
        ) as worker:
            try:
                deadline = time.monotonic() + 5
                while not (self.first / "reply.md").exists():
                    self.assertIsNone(worker.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                with subprocess.Popen(
                    [*self.cmd, "watch"],
                    cwd=self.root,
                    env=self.env,
                    stdout=subprocess.PIPE,
                    bufsize=0,
                ) as viewer:
                    try:
                        with selectors.DefaultSelector() as selector:
                            selector.register(viewer.stdout, selectors.EVENT_READ)

                            def read_until(label):
                                output = b""
                                while label not in output:
                                    self.assertTrue(selector.select(3))
                                    chunk = viewer.stdout.read(1024)
                                    self.assertTrue(chunk)
                                    output += chunk
                                return output

                            read_until(b"Started git diff")
                            item = {"type": "command_execution", "command": "tests/run dev"}
                            event = {"type": "item.started", "item": item}
                            with (self.first / "events.jsonl").open("a") as events:
                                print(json.dumps(event), file=events)
                            live = read_until(b"Started tests/run dev")
                            self.assertRegex(live, rb"\d{2}:\d{2}:\d{2}  Started tests/run dev")
                    finally:
                        viewer.terminate()
                self.call("status", 2)
            finally:
                (self.root / "release").touch()
            self.assertEqual(worker.wait(timeout=5), 0)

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
