#!/usr/bin/env python3
"""Exercise implementation turn recovery in an isolated checkout."""

import contextlib
import fcntl
import importlib.util
import io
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
from unittest import mock

ROOT = Path(__file__).resolve().parents[3]
THREAD = "11111111-2222-3333-4444-555555555555"
HELPER = ROOT / ".agents/skills/implement/run-agent.py"


RENEWAL = 4000000000


class Turns:
    """Cases every role must pass with every CLI. Each subclass names one pair."""

    launch_failure = 1

    def configure(self):
        """Copy the skill, so tests do not depend on its current settings."""
        skill = self.root / "skill"
        skill.mkdir()
        shutil.copyfile(HELPER, skill / HELPER.name)
        other = {"codex": "claude some-model", "claude": "codex latest"}[self.cli_name]
        agents = {self.role: self.agent, self.other: other}
        lines = [f"**{r.capitalize()} for new runs:** `{a}`\n" for r, a in agents.items()]
        (skill / "SKILL.md").write_text("".join(lines))
        return skill / HELPER.name

    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for name in ("claude", "codex"):
            shutil.copyfile(ROOT / "tests/fixtures/implementer.py", self.root / name)
            (self.root / name).chmod(0o700)
        self.cli = self.root / self.cli_name
        (self.root / "python3").symlink_to(sys.executable)
        self.env = dict(os.environ, HOME=str(self.root), PATH=str(self.root))
        self.helper = self.configure()
        self.cmd = [sys.executable, self.helper, "1.2"]
        self.plan_dir = self.root / "testlog/implement-1.2"
        self.run_dir = self.plan_dir / self.role
        self.prompt = self.run_dir / "prompt.md"
        self.first = self.run_dir / "turn-1"
        bwrap = self.root / "bwrap"
        bwrap.write_text(
            "#!/usr/bin/env python3\nimport json, os, sys\nfrom pathlib import Path\n"
            "split = sys.argv.index('--')\n"
            "Path(sys.argv[0]).with_name('bwrap-args').write_text(json.dumps(sys.argv[1:split]))\n"
            "os.execv(sys.argv[split + 1], sys.argv[split + 1 :])\n"
        )
        bwrap.chmod(0o700)
        self.call("init", role=None)
        self.assertEqual((self.run_dir / "agent").read_text(), f"{self.cli_name} {self.model}\n")

    def action(self, name, role):
        return [*self.cmd, name] + ([role] if role else [])

    def call(self, action, expected=0, role="own"):
        role = self.role if role == "own" else role
        result = subprocess.run(
            self.action(action, role), cwd=self.root, env=self.env, capture_output=True, timeout=10
        )
        self.assertEqual(result.returncode, expected, result)
        return result.stdout

    def limited_run(self, renews_early=False):
        """Run in process with a fake clock. Return the status, output and time waited."""
        spec = importlib.util.spec_from_file_location("run_agent", self.helper)
        helper = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(helper)
        clock = [RENEWAL - 5000]

        def sleep(seconds):
            clock[0] += seconds
            if renews_early or clock[0] >= RENEWAL:
                (self.root / "limited").unlink(missing_ok=True)

        output = io.StringIO()
        with (
            contextlib.chdir(self.root),
            mock.patch.dict(os.environ, self.env, clear=True),
            mock.patch.object(sys, "argv", ["run-agent", "1.2", "run", self.role]),
            mock.patch.object(helper.time, "sleep", sleep),
            mock.patch.object(helper.time, "time", lambda: clock[0]),
            contextlib.redirect_stdout(output),
        ):
            return helper.main(), output.getvalue(), clock[0] - (RENEWAL - 5000)

    def test_usage_limit_waits_then_continues_the_thread(self):
        self.prompt.write_text("limit")
        code, output, waited = self.limited_run()
        self.assertEqual(code, 0)
        self.assertIn("It renews at", output)
        self.assertGreaterEqual(waited, 5000)
        self.call("status")
        args, text, _ = json.loads((self.run_dir / "turn-2/reply.md").read_text())
        self.assertIn(THREAD, args)
        self.assertIn("usage limit", text)
        self.assertIn(str((self.first / "prompt.md").resolve()), text)

    def test_unknown_renewal_time_asks_instead_of_waiting(self):
        if self.cli_name == "codex":
            self.skipTest("Codex always reports a renewal time")
        self.prompt.write_text("unknown limit")
        self.call("run", 6)
        self.assertIn(b"unknown", self.call("status", 6))
        self.assertFalse((self.run_dir / "turn-2").exists())
        self.call("run")

    def test_preserve_turn_and_resume_original_thread(self):
        self.assertEqual(self.plan_dir.stat().st_mode & 0o777, 0o700)
        self.assertEqual(self.run_dir.stat().st_mode & 0o777, 0o700)
        (self.run_dir / "agent").write_text(f"{self.cli_name} saved-model\n")
        message = "line one\nPROMPT\n$literal\n"
        self.prompt.write_text(message)
        self.call("run")
        self.assertEqual(self.first.stat().st_mode & 0o777, 0o700)
        self.call("status")
        self.prompt.write_text("follow-up")
        self.call("run")
        args, text, directory = json.loads((self.first / "reply.md").read_text())
        self.assertEqual(text, message)
        self.assertEqual(args[args.index("--model") + 1], "saved-model")
        self.assertFalse({"resume", "--resume"} & set(args))
        self.assertEqual(Path(directory), self.directory().resolve())
        args, text, _ = json.loads((self.run_dir / "turn-2/reply.md").read_text())
        self.assertEqual(text, "follow-up")
        self.assertEqual(args[args.index("--model") + 1], "saved-model")
        self.assertEqual(args[args.index(self.resume) + 1], THREAD)
        self.check_restrictions(args)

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
        cli = self.cli
        for editor in (".vscode", ".vscodium-server"):
            with self.subTest(editor=editor):
                extensions = self.root / editor / "extensions"
                old = extensions / f"{self.extension}-1.9.0" / self.bundled
                new = extensions / f"{self.extension}-1.10.0-linux-x64" / self.bundled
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
            b"Agent sent an update",
        ):
            self.assertIn(label, output)
        self.assertNotIn(b"PRIVATE", output)
        self.assertNotIn(b"Passed", output)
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
            self.action("run", self.role), cwd=self.root, env=self.env, stdout=subprocess.DEVNULL
        ) as worker:
            try:
                deadline = time.monotonic() + 5
                while not (self.root / "waiting").exists():
                    self.assertIsNone(worker.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                with subprocess.Popen(
                    self.action("watch", self.role),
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
                            item = {"type": "command_execution", "command": "go vet"}
                            event = {"type": "item.started", "item": item}
                            with (self.first / "events.jsonl").open("a") as events:
                                print(json.dumps(event), file=events)
                            live = read_until(b"Started go vet")
                            self.assertRegex(live, rb"\d{2}:\d{2}:\d{2}  Started go vet")
                    finally:
                        viewer.terminate()
                self.call("status", 2)
            finally:
                (self.root / "release").touch()
            self.assertEqual(worker.wait(timeout=5), 0)

    def test_exec_failure_preserves_attempt_and_allows_retry(self):
        cli = self.cli
        original = cli.read_bytes()
        cli.write_text("#!/missing-interpreter\n")
        self.prompt.write_text("start")
        self.call("run", self.launch_failure)
        self.call("status", self.launch_failure)
        cli.write_bytes(original)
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
        for n, resumed in [(2, False), (3, True)]:
            args, *_ = json.loads((self.run_dir / f"turn-{n}/reply.md").read_text())
            self.assertEqual(self.resume in args, resumed)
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
        self.assertIn(b"exit status 17", self.call("status", 3))
        self.prompt.write_text("empty")
        self.call("run", 5)
        self.call("status", 5)

    def test_live_and_interrupted_turn(self):
        self.prompt.write_text("wait")
        with subprocess.Popen(
            self.action("run", self.role), cwd=self.root, env=self.env
        ) as supervisor:
            try:
                deadline = time.monotonic() + 5
                while not (self.root / "waiting").exists():
                    self.assertIsNone(supervisor.poll())
                    self.assertLess(time.monotonic(), deadline)
                    time.sleep(0.02)
                self.call("status", 2)
                other = self.plan_dir / self.other
                (other / "prompt.md").write_text("too early")
                self.call("run", 2, role=self.other)
                self.assertFalse((other / "turn-1").exists())
                supervisor.kill()
                supervisor.wait(timeout=5)
                self.prompt.write_text("continue")
                self.call("run", 2)
            finally:
                (self.root / "release").touch()
        deadline = time.monotonic() + 5
        while True:
            check = subprocess.run(
                self.action("status", self.role),
                cwd=self.root,
                env=self.env,
                capture_output=True,
                timeout=10,
            )
            if check.returncode != 2:
                break
            self.assertLess(time.monotonic(), deadline)
        self.assertEqual(check.returncode, 4)
        self.assertIn(b"interrupted", check.stdout)
        self.call("run")
        self.call("status")
        self.call("run", role=self.other)


class Claude(Turns):
    cli_name, resume = "claude", "--resume"
    agent, model = "claude claude-model", "claude-model"
    extension = "anthropic.claude-code"
    bundled = Path("resources/native-binary/claude")

    def check_restrictions(self, args):
        self.assertEqual(args[args.index("--permission-mode") + 1], "auto")
        denied = args.index("--disallowedTools")
        self.assertEqual(args[denied + 1 : denied + 3], ["Bash(git commit:*)", "Bash(git push:*)"])

    def test_error_result_is_not_a_reply(self):
        self.prompt.write_text("error")
        self.call("run", 5)


class Codex(Turns):
    agent, model = "codex latest", "newest"
    cli_name, resume = "codex", "resume"
    extension = "openai.chatgpt"
    machine = platform.machine().lower()
    arch = {"arm64": "aarch64", "amd64": "x86_64"}.get(machine, machine)
    bundled = Path("bin") / f"{platform.system().lower()}-{arch}" / "codex"

    def check_restrictions(self, args):
        self.assertIn('sandbox_mode="workspace-write"', args)
        self.assertIn('approval_policy="never"', args)

    def test_early_renewal_ends_the_wait(self):
        self.prompt.write_text("limit")
        code, _, waited = self.limited_run(renews_early=True)
        self.assertEqual(code, 0)
        self.assertLess(waited, 1000)

    def test_ordinary_failure_is_not_a_limit(self):
        self.prompt.write_text("fail")
        self.call("run", 3)
        self.assertFalse((self.first / "limit").exists())


class Implementer:
    role, other = "implementer", "reviewer"

    def directory(self):
        return self.root


class Reviewer:
    role, other = "reviewer", "implementer"

    def directory(self):
        return self.run_dir / "workspace"


class CodexImplementer(Implementer, Codex, unittest.TestCase):
    # Settings cases do not vary by role or CLI, so they run only here.

    def test_init_needs_both_agents(self):
        for name in ("claude", "codex"):
            with self.subTest(missing=name):
                shutil.rmtree(self.plan_dir, ignore_errors=True)
                (self.root / name).rename(self.root / "hidden")
                self.call("init", 1, role=None)
                self.assertFalse(self.plan_dir.exists())
                (self.root / "hidden").rename(self.root / name)

    def test_shipped_settings_are_valid(self):
        skill = HELPER.with_name("SKILL.md").read_text()
        (self.helper.parent / "SKILL.md").write_text(skill)
        shutil.rmtree(self.plan_dir)
        self.call("init", role=None)

    def test_invalid_settings_are_refused(self):
        shutil.rmtree(self.plan_dir)
        for setting in ("claude latest", "other model", "codex"):
            with self.subTest(setting=setting):
                line = f"**Implementer for new runs:** `{setting}`\n"
                (self.helper.parent / "SKILL.md").write_text(line)
                self.call("init", 1, role=None)
                self.assertFalse(self.plan_dir.exists())

    def test_role_is_required(self):
        self.call("run", 1, role=None)


class CodexReviewer(Reviewer, Codex, unittest.TestCase):
    pass


class ClaudeImplementer(Implementer, Claude, unittest.TestCase):
    pass


class ClaudeReviewer(Reviewer, Claude, unittest.TestCase):
    # bwrap starts, then fails to launch the CLI.
    launch_failure = 3

    def test_reviewer_cannot_write_to_the_project(self):
        self.prompt.write_text("start")
        self.call("run")
        mounts = json.loads((self.root / "bwrap-args").read_text())
        project, workspace = str(self.root.resolve()), str(self.directory().resolve())
        self.assertEqual(
            mounts,
            ["--dev-bind", "/", "/", "--ro-bind", project, project, "--bind", workspace, workspace],
        )


if __name__ == "__main__":
    unittest.main()
