"""Disposable project and explicit child environment for public command tests."""

import os
import shutil
from pathlib import Path
import subprocess
import tempfile
import unittest

from cli_fixture import ROOT, prepare
from project_identity import prefix


class Project(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.project = self.root / "project"
        self.project.mkdir()
        self.name = prefix(self.project)
        self.state = self.root / "state with spaces"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("JAILBOX_CONFIG_")}
        self.env["XDG_STATE_HOME"] = str(self.state)
        self.core = ROOT / "src/jailcore"
        self.frontend = ROOT / "src/jailbox"

    def command(self, *args, cwd=None, env=None, status=0, data=b"", timeout=None):
        result = subprocess.run(
            args,
            cwd=cwd or self.project,
            env=self.env | (env or {}),
            input=data,
            capture_output=True,
            timeout=timeout,
        )
        if status is None:
            self.assertNotEqual(result.returncode, 0, result)
        else:
            self.assertEqual(result.returncode, status, result)
        return result

    def launch(self, *args, **options):
        return self.command(self.core, *args, **options)


class Machine(Project):
    def setUp(self):
        super().setUp()
        self.env.update(prepare(self.root, self.project))
        self.engine = Path(self.env["CONVERGENCE_ENGINE"])
        self.log = Path(self.env["CONVERGENCE_LOG"])
        self.generation = Path(self.env["CONVERGENCE_GENERATION"])

    def snapshot(self):
        return {
            p: p.read_bytes()
            for base in (self.engine, self.state)
            for p in base.rglob("*")
            if not p.is_symlink() and p.is_file()
        }

    def assert_unchanged(self, before):
        self.assertEqual(before, self.snapshot())
        self.assertNotRegex(
            self.log.read_text(), r"(?m)^(run|start|stop|rm|sync|network create|volume create)"
        )

    def refuse_up(self, diagnostic, **changes):
        result = self.launch("up", env=changes, status=None)
        self.assertNotIn(b"Sandbox is ready", result.stdout)
        self.assertRegex(result.stderr.decode(), diagnostic)
        return result


class FaultMachine(Machine):
    """Use the gate's fault-enabled core in an isolated runtime layout."""

    def setUp(self):
        super().setUp()

        runtime = self.root / "runtime"
        (runtime / "libexec").mkdir(parents=True)
        shutil.copy(os.environ["CONVERGENCE_TEST_CORE"], runtime / "libexec/jailbox-core")
        self.core = runtime / "jailcore"
        self.core.symlink_to("libexec/jailbox-core")
        for path in ("container", "libexec/images", "libexec/linux-amd64", "libexec/linux-arm64"):
            (runtime / path).symlink_to(ROOT / "src" / path)
        self.volume = self.engine / f"volume.{self.name}-home"
        self.container = self.engine / f"container.{self.name}"
        self.proxy = self.engine / f"container.{self.name}-proxy"
        self.key = self.generation / "key"
        self.log.touch()

    def up(self, **env):
        return self.launch("up", env=env)
