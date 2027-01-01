from pathlib import Path
import sys
import unittest
import os

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project
from cli_fixture import committed_project


class Boundary(Project):
    def test_resolution(self):
        home = self.root / "home"
        (home / "project").mkdir(parents=True)
        self.state.mkdir()
        self.env.update(HOME=str(home), JAILBOX_CONFIG_DEV_IMAGE="example.invalid/dev")
        for path in (home / "project", self.project):
            committed_project(path)
            self.launch("validate", cwd=path)
        for path in ("/", self.root, home):
            self.assertIn(
                b"contains host HOME", self.launch("validate", cwd=path, status=None).stderr
            )
        for suffix in ("state", "missing/state", "../project/state"):
            result = self.launch(
                "validate", env={"XDG_STATE_HOME": str(self.project / suffix)}, status=None
            )
            self.assertIn(b"contains jailbox runtime state", result.stderr)
        # The state root can be outside the checkout while the per-project
        # directory would be inside it.
        projects = self.state / "jailbox/projects"
        projects.mkdir(parents=True)
        self.assertIn(
            b"contains jailbox runtime state",
            self.launch("project-check", cwd=projects, status=1).stderr,
        )
        self.assertFalse(list(projects.iterdir()))
        alias = self.root / "alias"
        alias.symlink_to(self.project)
        dangling = self.root / "dangling"
        dangling.symlink_to(alias / "missing")
        loop = self.root / "loop"
        loop.symlink_to("loop")
        tool = self.root / "bin/podman"
        tool.parent.mkdir()
        tool.write_text('#!/bin/sh\necho called >> "$BOUNDARY_ENGINE_LOG"\nexit 125\n')
        tool.chmod(0o755)
        log = self.root / "engine"
        self.env.update(PATH=f"{tool.parent}:{os.environ['PATH']}", BOUNDARY_ENGINE_LOG=str(log))
        for command in ("validate", "up", "connection-info"):
            for key, path, message in [
                ("HOME", self.project, "contains host HOME"),
                ("HOME", alias, "contains host HOME"),
                ("XDG_STATE_HOME", self.project / "state", "contains jailbox runtime state"),
                ("XDG_STATE_HOME", alias / "state", "contains jailbox runtime state"),
                ("HOME", dangling, "cannot resolve host HOME"),
                ("XDG_STATE_HOME", dangling, "contains jailbox runtime state"),
                ("XDG_STATE_HOME", loop, "cannot resolve runtime state"),
            ]:
                with self.subTest(command=command, key=key, path=path):
                    self.assertIn(
                        message,
                        self.launch(command, env={key: str(path)}, status=None).stderr.decode(),
                    )
                    for target in (log, self.project / "state", self.project / "missing"):
                        self.assertFalse(target.exists())


if __name__ == "__main__":
    unittest.main()
