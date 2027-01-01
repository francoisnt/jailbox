"""Share only verified server archives, with one writer per platform."""

from dataclasses import dataclass
import fcntl
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import time
from project_identity import seed_identity
from resource_ledger import record
from workspace import CORE, LIB, image


@dataclass(frozen=True)
class Cache:
    editor: str
    version: str
    commit: str
    arch: str

    def __post_init__(self):
        if self.editor not in ("code", "codium") or any(
            not re.fullmatch(r"[A-Za-z0-9._-]+", x) or x in (".", "..")
            for x in (self.version, self.commit, self.arch)
        ):
            raise ValueError("invalid editor cache identity")

    @property
    def root(self):
        base = Path(os.getenv("XDG_CACHE_HOME") or Path.home() / ".cache")
        return base / "jailbox/editor-server" / self.editor / f"{self.version}-{self.commit}"

    @property
    def relative(self):
        return Path(".vs" + self.editor + "-server") / "bin" / self.commit

    def prune(self):
        self.root.mkdir(parents=True, exist_ok=True)
        for old in self.root.parent.iterdir():
            if (
                old != self.root
                and old.is_dir()
                and not old.is_symlink()
                and not old.name.startswith(".")
            ):
                shutil.rmtree(old)

    def archive(self, name):
        platform = "alpine" if name == "alpine" else "linux"
        return self.root / f"{platform}-{self.arch}.tar.gz"

    def valid(self, path):
        if not path.is_file() or path.is_symlink():
            return False
        result = subprocess.run(["tar", "-tzf", path], capture_output=True)
        return (
            not result.returncode
            and f"{self.commit}/bin/{self.editor}-server".encode() in result.stdout.splitlines()
        )

    def seed(self, case):
        path = self.archive(case.name)
        if not self.valid(path):
            print("Editor server cache miss", path)
            return False
        # Once the volume exists, core requires a matching directory record.
        check = subprocess.run(
            [CORE, "project-check"],
            cwd=case.root,
            env=case.env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            check=True,
        )
        helper = case.ctr + "-seed"
        record(case.stage.ledger, [("volume", case.home), ("container", helper)])
        case.run("podman", "volume", "create", "--opt", "o=uid=0,gid=0", case.home)
        try:
            case.run(
                "podman",
                "run",
                "--rm",
                "-i",
                "--name",
                helper,
                "--network=none",
                "--userns=keep-id",
                "--user",
                f"{os.getuid()}:{os.getgid()}",
                "--entrypoint",
                "/bin/bash",
                "-v",
                f"{case.home}:/home/jailbox",
                "-v",
                f"{path}:/seed/server.tar.gz:ro,z",
                image(case.name, "wrapper"),
                "-s",
                "--",
                self.relative,
                self.editor + "-server",
                input=(LIB / "editor/seed-cache.sh").read_bytes(),
            )
        except subprocess.CalledProcessError:
            print("Cache seeding failed, retrying with a fresh home")
            case.run("podman", "volume", "rm", "-f", case.home)
            return False
        seed_identity(case.state, check)
        print("Editor server cache hit", path)
        return True

    def capture(self, case):
        path = self.archive(case.name)
        if self.valid(path):
            return
        with path.with_suffix(".flock").open("a") as lock:
            deadline = time.monotonic() + 60
            while True:
                try:
                    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
                    break
                except BlockingIOError:
                    if time.monotonic() >= deadline:
                        print("Warning: editor server cache lock timeout")
                        return
                    time.sleep(0.2)
            if self.valid(path):
                return
            with tempfile.TemporaryDirectory(dir=self.root) as folder:
                tmp = Path(folder) / "server.tar.gz"
                with tmp.open("wb") as output:
                    status = subprocess.run(
                        [
                            *case.ssh,
                            f"test -d '/home/jailbox/{self.relative}' && tar -C '/home/jailbox/{self.relative.parent}' -czf - '{self.commit}'",
                        ],
                        stdout=output,
                    ).returncode
                if not status and self.valid(tmp):
                    tmp.chmod(0o600)
                    tmp.replace(path)
                    print("Cached editor server", path)
                else:
                    print("Warning: could not capture editor server cache")
