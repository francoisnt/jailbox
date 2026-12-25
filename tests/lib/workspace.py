"""Common ownership and naming for real headless and editor projects."""

from pathlib import Path
import os
import sys
import shutil
import subprocess
import tempfile
from project_identity import prefix
from runner_log import ROOT
import resource_ledger as ledger

sys.path.insert(0, str(ROOT / "scripts/lib"))
from dependency_updates import read_env, validate
from image_stages import IMAGES

CLI = ROOT / "src/jailbox"
CORE = ROOT / "src/jailcore"
FIXTURES = ROOT / "tests/fixtures"
LIB = ROOT / "tests/lib"


def base_images():
    pins = read_env(ROOT / "versions.env")
    images = {}
    for name in IMAGES:
        key = f"BASE_IMAGE_{name.upper()}"
        if key in pins:
            images[name] = validate(key, pins[key])
    return images


def image(name, kind="test"):
    return "jailbox-" + kind + "-" + ("debian" if name == "egress" else name)


def require_images(names, *, wrappers=False):
    for name in names:
        for kind in ("test", "wrapper") if wrappers else ("test",):
            tag = image(name, kind)
            if subprocess.run(["podman", "image", "exists", tag]).returncode:
                raise RuntimeError(
                    f"{tag} unavailable. Run tests/integration/wrapper-images.py first."
                )


class Workspace:
    def __init__(self, stage, kind):
        self.stage = stage
        self.name = stage.name
        self.image = image(self.name)
        self.logs = stage.logs
        self.root = Path(
            tempfile.mkdtemp(dir="/tmp", prefix=f"jailbox-{kind}-{self.name}-")
        ).resolve()
        try:
            ledger.record(stage.ledger, ledger.project_resources(self.root))
        except BaseException:
            self.root.rmdir()
            raise
        self.ctr = prefix(self.root)
        self.home = self.ctr + "-home"
        self.key = self.ctr[-12:]
        state = Path(os.getenv("XDG_STATE_HOME") or Path.home() / ".local/state") / "jailbox"
        self.state = state / "projects" / self.key
        self.profile = state / "editor-profiles" / self.key
        self.generation = self.state / "ssh-generation"
        self.config = self.generation / "ssh_config"
        self.ssh = ["ssh", "-F", self.config, "-o", "ConnectTimeout=3", self.ctr]
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("JAILBOX_CONFIG_")}

    def run(self, *args, env=None, **opts):
        return self.stage.run(*args, cwd=self.root, env=self.env if env is None else env, **opts)

    def cleanup(self):
        self.run(CORE, "--clean")
        shutil.rmtree(self.root)

    def remote(self, command, **options):
        return self.run(*self.ssh, command, **options)

    def exists(self, kind, name, expected):
        status = subprocess.run(["podman", kind, "exists", name]).returncode
        if status != int(not expected):
            raise AssertionError(
                f"{kind} {name} exists returned {status}, expected {int(not expected)}"
            )

    def git_identity(self, path, name, email):
        self.env = {k: v for k, v in self.env.items() if not k.startswith("GIT_")}
        path.write_text(f"[user]\n name = {name}\n email = {email}\n")
        self.env.update(GIT_CONFIG_GLOBAL=str(path), GIT_CONFIG_NOSYSTEM="1")
