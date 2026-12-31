from pathlib import Path
import sys
import unittest
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project
from cli_fixture import committed_project


class Validate(Project):
    def test_inputs(self):
        alias = self.root / "project-alias"
        alias.symlink_to(self.project)
        tools = self.root / "bin"
        tools.mkdir()
        committed_project(self.project)
        (tools / "ssh").symlink_to(shutil.which("ssh"))
        (tools / "git").symlink_to(shutil.which("git"))
        self.env.update(PATH=str(tools), PWD=str(alias))

        def validate(valid, *args, **env):
            result = self.launch(
                *(args or ("validate",)), cwd=alias, env=env, status=0 if valid else None
            )
            if valid:
                self.assertIn(b"Configuration and local launch inputs", result.stdout)
            else:
                self.assertFalse(result.stdout, result)
                self.assertTrue(result.stderr, result)
            self.assertFalse(self.state.exists())
            return result.stderr

        config = self.project / "jailbox.conf"
        config.write_text("invalid configuration $(touch injected)\n")
        config.chmod(0o644)
        validate(False)
        file = self.project / "Containerfile"
        file.write_text("FROM debian\n")
        file.chmod(0o644)
        validate(True)
        validate(False, "--config", "jailbox.conf", "validate")
        validate(False, "validate", "extra")
        for key, value in dict(
            UNKNOWN="x",
            EPHEMERAL_HOME="bad",
            EGRESS_ALLOW_1="example.com",
            READONLY_PATHS_0="../outside",
            DEV_BUILD_CONTEXT="missing",
            DEV_CONTAINERFILE="missing",
        ).items():
            with self.subTest(key=key):
                validate(False, **{"JAILBOX_CONFIG_" + key: value})
        (self.project / "context space").mkdir()
        validate(True, JAILBOX_CONFIG_DEV_BUILD_CONTEXT="context space")
        (self.project / "link").symlink_to("context space")
        validate(False, JAILBOX_CONFIG_DEV_BUILD_CONTEXT="link")
        file.chmod(0)
        validate(False)
        file.chmod(0o644)
        file.unlink()
        file.mkdir()
        validate(False, JAILBOX_CONFIG_DEV_CONTAINERFILE=file.name)
        validate(
            True,
            JAILBOX_CONFIG_DEV_IMAGE="example",
            JAILBOX_CONFIG_DEV_CONTAINERFILE=file.name,
            JAILBOX_CONFIG_DEV_BUILD_CONTEXT="link",
        )
        file.rmdir()
        docker = self.project / "Dockerfile"
        docker.write_text("FROM debian\n")
        docker.chmod(0o644)
        validate(True)
        missing = self.root / "missing"
        self.assertIn(b"cannot resolve host HOME", validate(False, HOME=str(missing)))
        self.assertFalse(missing.exists())
        outside = self.root / "outside.Containerfile"
        outside.write_bytes(docker.read_bytes())
        outside.chmod(0o644)
        validate(True, JAILBOX_CONFIG_DEV_CONTAINERFILE=str(outside))
        self.assertIn(
            b"cannot resolve runtime state", validate(False, XDG_STATE_HOME=str(outside / "state"))
        )
        self.assertFalse((self.project / "injected").exists())
        validate(False, "doctor")


if __name__ == "__main__":
    unittest.main()
