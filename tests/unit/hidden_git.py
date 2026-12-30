from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine


class HiddenGit(Machine):
    def test_launch(self):
        self.env.update(XDG_CONFIG_HOME=str(self.root / "xdg"))
        self.command("git", "init", "-q", "-b", "main")
        result = self.refuse_up("cannot read the host HEAD commit")
        self.assertIn(b"review and commit the intended files on a branch", result.stderr)
        self.assertFalse(result.stdout or self.log.exists())
        rules = "private\nabsent/\n"
        ignore = self.project / ".gitignore"
        ignore.write_text(rules)
        (self.project / "tracked").write_text("fixture")
        self.command("git", "add", "tracked")
        self.command("git", "commit", "-qm", "baseline")
        branch = self.project / ".git/refs/heads/main"
        original = branch.read_bytes()
        branch.write_text(f"{1:040d}\n")
        result = self.refuse_up("Otherwise check HEAD and repository access")
        self.assertFalse(result.stdout or self.log.exists())
        branch.write_bytes(original)
        (self.project / "private").write_text("host")
        self.env.update(JAILBOX_CONFIG_GIT_RELAY="off", JAILBOX_CONFIG_HIDDEN_PATHS_0="private")

        def refuse_unignored():
            before = self.snapshot()
            ignore.write_text("")
            self.refuse_up("not ignored by Git")
            self.assertIn(b"not ignored by Git", self.launch("validate", status=None).stderr)
            self.assertEqual(before, self.snapshot())
            ignore.write_text(rules)

        refuse_unignored()
        self.assertFalse(self.log.exists())
        self.launch("validate")
        self.launch("up")
        refuse_unignored()
        self.launch("up")
        self.command("podman", "stop", self.name)
        refuse_unignored()
        self.launch("stop")
        self.refuse_up("path does not exist", JAILBOX_CONFIG_HIDDEN_PATHS_0="absent")
        self.env.update(JAILBOX_CONFIG_GIT_RELAY="hold", JAILBOX_CONFIG_HIDDEN_PATHS_0="absent")
        self.launch("validate")
        refuse_unignored()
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

        relay = self.generation.parent / "git-relay"
        relay.mkdir(mode=0o700)
        relay.chmod(0o700)
        self.command("git", "clone", "-q", "--no-local", self.project, relay / "clone")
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
