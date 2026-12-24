"""Run repository tools against disposable checkouts with a local Git identity."""

import os
import shutil
import sys
from cli_case import Project
from runner_log import ROOT


class Tools(Project):
    def setUp(self):
        super().setUp()
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.env = {k: v for k, v in self.env.items() if not k.startswith("GIT_")}
        self.env.update(GIT_CONFIG_NOSYSTEM="1", GIT_CONFIG_GLOBAL=os.devnull)
        self.path = f"{self.bin}:{self.env['PATH']}"

    def put(self, name, data):
        path = self.project / name
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(data)
        return path

    def copy(self, *names):
        for name in names:
            path = self.project / name
            path.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(ROOT / name, path)

    def install(self, name, fixture):
        path = self.bin / name
        shutil.copy(ROOT / "tests/fixtures" / fixture, path)
        path.chmod(0o755)
        return path

    def git(self, *args, **kw):
        return (
            self.command(
                "git",
                "-c",
                "user.name=Fixture",
                "-c",
                "user.email=fixture@example.invalid",
                *args,
                **kw,
            )
            .stdout.decode()
            .rstrip("\n")
        )

    def script(self, name, *args, status=0, **env):
        script = self.project / "scripts" / (name + ".py")
        if script.exists():
            return self.command(sys.executable, script, *args, status=status, env=env)
        return self.command("bash", script.with_suffix(".sh"), *args, status=status, env=env)
