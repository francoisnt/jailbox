from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine


class Forwarding(Machine):
    def test_lifetime(self):
        state = self.generation.parent / "forwarding"

        self.launch("up")
        self.assertTrue((state / "requests.sock").is_socket())
        before = self.snapshot()
        self.launch("up")
        self.assertEqual(before, self.snapshot())
        self.launch("stop")
        for recovery in ("stop", "--clean"):
            self.launch("up")
            self.command("podman", "rm", "-f", self.name)
            self.launch("status")
            state.chmod(0)
            try:
                result = self.launch(recovery, status=None)
            finally:
                state.chmod(0o700)
            self.assertIn(b"forwarding state", result.stdout + result.stderr)
            self.command("podman", "network", "exists", self.name + "-net")
            self.assertTrue(self.generation.is_dir() and state.is_dir())
            self.launch(recovery)
            self.assertFalse(state.exists())


class Clone(Machine):
    def test_requirements(self):
        def refusal(diagnostic, **env):
            for command in ("up", "validate"):
                result = self.launch(command, env=env, status=None)
                self.assertRegex(result.stderr.decode(), diagnostic)
                self.assertFalse(result.stdout or self.log.exists())

        refusal("GIT_RELAY.*direct.*hold", JAILBOX_CONFIG_GIT_RELAY="off")
        refusal(
            "unknown configuration variable.*HIDDEN_PATHS", JAILBOX_CONFIG_HIDDEN_PATHS_0="private"
        )
        (self.project / ".git").rename(self.root / "saved")
        refusal("git init.*review.*first commit")
        self.assertFalse((self.project / ".git").exists())
        self.command("git", "init", "-q", "-b", "main")
        refusal("at least one commit on the current branch")
        self.command("git", "rev-parse", "--verify", "HEAD", status=None)
        (self.project / ".git/refs/heads/main").write_text(f"{1:040d}\n")
        refusal("Otherwise check HEAD and repository access")

    def test_launch(self):
        self.command("git", "remote", "add", "jailbox-check", self.root / "upstream")
        before = self.snapshot()
        self.log.write_bytes(b"")
        for command in ("up", "validate"):
            result = self.launch(command, status=None)
            self.assertIn(
                b"Error: Git relay: a host Git remote already uses jailbox-check; rename it and retry",
                result.stderr.splitlines(),
            )
            self.assertNotIn(b"Run 'jailbox stop'", result.stderr)
        self.assert_unchanged(before)
        self.assertFalse(self.log.read_bytes())
        self.command("git", "remote", "remove", "jailbox-check")
        self.check_tag_rollback()
        self.launch("up")
        self.launch("stop")

        relay = self.generation.parent / "git-relay"
        (relay / "clone/uncommitted").write_text("work")
        before = self.snapshot()
        self.log.write_bytes(b"")
        result = self.refuse_up("Set EPHEMERAL_HOME=false", JAILBOX_CONFIG_EPHEMERAL_HOME="true")
        self.assertRegex(
            result.stderr,
            b"skip new-home setup.*Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone.*ephemeral mode.*original launch",
        )
        self.assertFalse(result.stdout)
        self.assert_unchanged(before)

    def check_tag_rollback(self):
        options = dict(
            CONVERGENCE_TRACK_IMAGE_TAGS="true",
            JAILBOX_CONFIG_DEV_IMAGE="",
            CONVERGENCE_GIT_CONFIG_STATUS="3",
        )
        file = self.project / "Containerfile"
        file.write_text("FROM localhost/convergence\n")
        file.chmod(0o644)
        old = f"{3:064d}"
        wrapper = self.engine / f"image.{self.name}-image"
        dev = self.engine / f"image.{self.name}-dev"
        wrapper.write_text(old + "\n")
        before = self.snapshot()
        self.log.write_bytes(b"")
        collision = "a sandbox Git remote already uses jailbox-check"
        error = self.refuse_up(collision, **options).stderr.decode()
        path = self.generation.parent / "git-relay/clone/.git/config"
        self.assertIn(f"On the host, open '{path}' in a text editor.", error.splitlines())
        self.assertIn('Rename or remove the [remote "jailbox-check"] section', error)
        self.assertIn("section in that file.", error)
        self.assertRegex(
            error, "Repeat your original launch.*--config.*matching machine environment"
        )
        self.assertNotIn("Run 'jailbox stop'", error)
        tag = f"localhost/{self.name}-image:latest"
        image = self.env["CONVERGENCE_IMAGE"]
        for line in (
            "git-config",
            f"image tag {old} {tag}",
            f"image untag {image} localhost/{self.name}-dev:latest",
        ):
            self.assertIn(line, self.log.read_text().splitlines())
        self.assertEqual(before, self.snapshot())
        result = self.refuse_up(collision, CONVERGENCE_FAIL_RESTORE_TAG=tag, **options)
        self.assertEqual(result.returncode, 1)
        self.assertFalse(dev.exists())
        self.assertIn(
            f"rollback could not restore project image tag '{tag}'", result.stderr.decode()
        )
        self.log.write_bytes(b"")
        options["CONVERGENCE_GIT_CONFIG_STATUS"] = "1"
        self.refuse_up("could not synchronize sandbox Git remotes", **options)
        self.assertIn("git-config", self.log.read_text().splitlines())
        self.assertNotRegex(self.log.read_text(), r"(?m)^image (tag|untag) ")
        for path in (dev, wrapper):
            self.assertEqual(path.read_text().strip(), image)


if __name__ == "__main__":
    unittest.main()
