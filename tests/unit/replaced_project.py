"""Project reuse decisions through the public commands and a real terminal."""

from pathlib import Path
import subprocess
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine
from cli_fixture import committed_project
from project_identity import seed_identity
from shell_terminal import Terminal

QUESTION = b"Keep using the existing sandbox?"
CONFIG = "DEV_IMAGE=localhost/convergence\nGIT_RELAY=direct\n"


class Replacement(Machine):
    def setUp(self):
        super().setUp()
        self.dir = self.generation.parent
        self.record = self.dir / "project-identity"
        self.config = self.project / "jailbox.conf"
        self.config.write_text(CONFIG)
        self.grant = self.state / "jailbox/permissions" / (self.name[-12:] + "-direct")
        self.original = self.root / "original"
        self.clone = self.dir / "git-relay/clone"
        self.env.update(
            HOME=str(self.root),
            CONVERGENCE_SHELL_DIRECTORY=str(self.clone),
            CONVERGENCE_EXEC_PROJECT=str(self.clone),
        )
        self.log.touch()

    def ask(self, *args, answer=b"yes\n", status=1):
        output = self.root / "terminal"
        with Terminal(
            [self.frontend, *args], self.project, output, env=self.env, stderr_tty=True
        ) as tty:
            tty.send(answer)
            actual = tty.finish()
        error = bytes(tty.data)
        self.assertEqual(actual, status, error)
        self.assertEqual(error.count(QUESTION), 1, error)
        return error, tty.data

    def fresh_clone(self):
        self.project.rename(self.original)
        self.command("git", "clone", "-q", "--no-local", self.original, self.project, cwd=self.root)
        self.command("git", "remote", "remove", "origin")
        self.config.write_text(CONFIG)

    def test_refuse(self):
        seed_identity(self.dir, self.launch("project-check"))
        self.fresh_clone()
        before = self.snapshot()
        for args in ([], ["--no-editor"], ["shell"], ["exec", "true"]):
            result = self.command(self.frontend, *args, status=1, data=b"yes\n")
            self.assertIn(b"terminal", result.stderr)
            self.assertNotIn(QUESTION, result.stderr)
            for answer in (b"\n", b"n\n", b"\x04"):
                error, _ = self.ask(*args, answer=answer)
                self.assertIn(b"jailbox --clean", error)
                self.assertIn(b"unpublished", error)
                self.assertNotIn(b"Allow this host access?", error)
        with Terminal(
            [self.frontend, "exec", "true"], self.project, self.root / "hidden", env=self.env
        ) as tty:
            tty.finish(expected=1)
        error = (self.root / "hidden.stderr").read_bytes()
        self.assertIn(b"terminal", error)
        self.assertNotIn(QUESTION, error)
        with (self.root / "input").open("w+b") as stream:
            stream.write(b"yes\npayload")
            stream.seek(0)
            result = subprocess.run(
                [self.frontend, "exec", "cat"],
                cwd=self.project,
                env=self.env,
                stdin=stream,
                capture_output=True,
            )
            self.assertEqual(result.returncode, 1)
            self.assertEqual(stream.tell(), 0)
        for args in (["up"], ["exec", "true"], ["connection-info"]):
            result = self.launch(*args, status=1)
            self.assertIn(b"jailcore --clean", result.stderr)
        self.assert_unchanged(before)
        self.project.rename(self.root / "fresh")
        self.original.rename(self.project)
        self.assertTrue(self.launch("project-check").stdout.startswith(b"ok "))

    def test_worktree_and_incomplete_state(self):
        self.project.rename(self.original)
        self.command("git", "worktree", "add", "--detach", self.project, cwd=self.original)
        self.assertNotEqual(
            self.launch("project-check").stdout,
            self.launch("project-check", cwd=self.original).stdout,
        )
        self.dir.mkdir(parents=True, mode=0o700)
        leftover = self.dir / "partial"
        leftover.touch()
        self.refuse_up("jailcore --clean")
        self.launch("reset")
        self.assertTrue(leftover.exists())
        self.refuse_up("jailcore --clean")
        self.launch("--clean")
        self.assertFalse(self.dir.exists())
        volume = self.engine / f"volume.{self.name}-home"
        volume.write_text("false")
        self.refuse_up("jailcore --clean")
        self.assertIn(b"terminal", self.launch("project-check", status=1).stderr)
        self.launch("--clean")

    def test_bad_record(self):
        self.dir.mkdir(parents=True, mode=0o700)
        self.record.write_bytes(b"broken")
        self.record.chmod(0o600)
        for mode in (0o600, 0o644):
            self.record.chmod(mode)
            for cli, args in ((self.frontend, ["--no-editor"]), (self.core, ["up"])):
                result = self.command(cli, *args, status=1)
                self.assertIn(b"identity record", result.stderr)
                self.assertNotIn(QUESTION, result.stderr)
                self.assertEqual(self.record.read_bytes(), b"broken")
        self.launch("--clean")

    def test_yes_before_failure(self):
        for args in ([], ["--no-editor"], ["shell"], ["exec", "true"]):
            self.dir.mkdir(parents=True, exist_ok=True, mode=0o700)
            (self.dir / "partial").touch()
            self.record.unlink(missing_ok=True)
            self.grant.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
            self.grant.write_bytes(b"old")
            self.config.write_text("invalid\n")
            error, _ = self.ask(*args)
            if args and args[0] in ("exec", "shell"):
                self.assertIn(b"ephemeral home", error)
            self.assertFalse(self.grant.exists())
            self.assertTrue(self.record.read_bytes().startswith(b"pending "))
            again = self.command(self.frontend, *args, status=1)
            self.assertNotIn(b"terminal", again.stderr)
            self.assertNotIn(QUESTION, again.stderr)

    def test_missing_podman(self):
        for args in (["--no-editor"], ["exec", "true"]):
            result = self.command(self.frontend, *args, env={"PATH": str(self.root)}, status=1)
            self.assertIn(b"required command not found: podman", result.stderr)

    def test_failed_launch(self):
        self.env.update(CONVERGENCE_FAIL_PROBE="true")
        self.refuse_up("could not check development image")
        self.assertFalse(self.record.exists())
        self.fresh_clone()
        self.refuse_up("could not check development image")
        self.assertFalse(self.record.exists())
        # A failed launch with existing state still remembers consent.
        self.dir.mkdir(parents=True, exist_ok=True, mode=0o700)
        (self.dir / "partial").touch()
        self.refuse_up("jailcore --clean")
        error, _ = self.ask("--no-editor", answer=b"y\ny\n")
        self.assertIn(b"could not check development image", error)
        self.assertTrue(self.record.read_bytes().startswith(b"pending "))
        self.assertTrue(self.grant.exists())
        self.launch("reset")
        self.assertTrue(self.record.read_bytes().startswith(b"pending "))

    def test_running_recovery(self):
        def launch(data=b"", status=0):
            return self.command(self.frontend, "--no-editor", data=data, status=status)

        launch(b"y\n")
        remote = self.command("git", "remote", "get-url", "jailbox").stdout
        first = self.record.read_bytes()
        self.assertEqual(self.record.stat().st_mode & 0o777, 0o600)
        launch()
        self.assertEqual(self.record.read_bytes(), first)
        (self.clone / "unsaved").write_text("my work\n")
        self.fresh_clone()
        _, data = self.ask("shell", answer=b"y\nunset HISTFILE; cat unsaved; exit\n", status=0)
        self.assertIn(b"my work", data)
        self.assertFalse(self.grant.exists())
        self.assertEqual(self.command(self.frontend, "exec", "cat", "unsaved").stdout, b"my work\n")
        for args in (["exec", "true"], ["--no-editor"]):
            self.record.unlink()
            if args[0] == "exec":
                self.ask(*args, status=0)
                error = launch(status=1).stderr
            else:
                error, _ = self.ask(*args, answer=b"yes\nn\n")
                self.assertLess(error.index(QUESTION), error.index(b"Allow this host access?"))
            self.assertIn(b"Allow this host access?", error)
            self.assertFalse(self.grant.exists())
            failed = self.command(
                self.frontend,
                "--no-editor",
                data=b"y\n",
                env={"CONVERGENCE_SESSION_RESULT": "hardening"},
                status=1,
            )
            self.assertIn(b"hardening", failed.stderr)
            self.assertIn(b"Run 'jailbox' first", self.launch("review-prepare", status=1).stderr)
            if args[0] == "exec":
                self.assertNotIn(b"jailbox", self.command("git", "remote").stdout.splitlines())
            launch(b"y\n")
            self.assertEqual(self.command("git", "remote", "get-url", "jailbox").stdout, remote)
            self.assertTrue(self.record.read_bytes().startswith(b"ready "))
        self.project.rename(self.root / "second")
        self.project.mkdir()
        committed_project(self.project)
        self.config.write_text("DEV_IMAGE=other\n")
        error, _ = self.ask("exec", "true")
        for part in (b"jailbox stop", b"ephemeral home", b"original settings"):
            self.assertIn(part, error)
        self.command(self.frontend, "stop")
        launch()
        self.assertEqual(self.command(self.frontend, "exec", "cat", "unsaved").stdout, b"my work\n")
        self.launch("reset")
        self.assertTrue(self.record.exists())
        self.launch("--clean")
        self.assertFalse(self.record.exists())


if __name__ == "__main__":
    unittest.main()
