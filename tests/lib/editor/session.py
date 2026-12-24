"""Check isolated editor processes and fresh extension host records."""

import os
import re
import signal
import subprocess
import time

from workspace import LIB, Workspace
from stages import optional


def until(observe, seconds, interval=1):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        if value := observe():
            return value
        time.sleep(interval)
    raise TimeoutError(f"{observe.__name__} timed out after {seconds}s")


class Session(Workspace):
    def pids(self):
        output = subprocess.check_output(["ps", "-eo", "pid=,args="], text=True)
        result = []
        for line in output.splitlines():
            if str(self.profile) not in line:
                continue
            pid, command = line.split(None, 1)
            if re.search("codium|code|electron", command.split()[0]) and int(pid) != os.getpid():
                result.append(int(pid))
        return result

    def close(self):
        if not self.pids():
            return
        subprocess.run(
            [
                self.binary,
                "--user-data-dir",
                self.profile,
                "--reuse-window",
                "--remote",
                "ssh-remote+" + self.ctr,
                "/home/jailbox/project",
                "--command",
                "workbench.action.closeWindow",
            ],
            capture_output=True,
        )

        def stopped():
            return not self.pids()

        try:
            until(stopped, 2, 0.5)
        except TimeoutError:
            for pid in self.pids():
                try:
                    os.kill(pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
            until(stopped, 10, 0.5)

    def connections(self):
        result = subprocess.run(
            [*self.ssh, "bash -s"],
            input=(LIB / "editor/connections.sh").read_bytes(),
            capture_output=True,
        )
        if result.returncode:
            return set()
        return set(result.stdout.splitlines()) - {b""}

    def ready(self, baseline=frozenset(), timeout=None):
        def fresh_connection():
            return self.connections() - baseline

        until(fresh_connection, timeout or self.timeout)

    def diagnostics(self):
        print(f"Failed {self.name} in {self.root}, container {self.ctr}, config {self.config}")
        for name in (
            ".jailbox-editor-run-id",
            ".vscode/jailbox-validate.sh",
            ".vscode/tasks.json",
            *self.artifacts,
        ):
            path = self.root / name
            print(name, path.read_text(errors="replace") if path.is_file() else "(missing)")
        for folder, count in [(self.launch_logs, 80), (self.profile / "logs", 160)]:
            for path in folder.rglob("*"):
                if path.is_file() and path.suffix in (".log", ".txt"):
                    print(path, optional("tail", "-n", str(count), path))
        print(optional("find", self.profile, "-maxdepth", "4").splitlines()[:200])
        for line in optional("ps", "-eo", "pid=,ppid=,args=").splitlines():
            if re.search("codium|code|remote-ssh", line):
                print(line)
        if self.config.exists():
            for section in ("workspace", "proxy", "directories", "settings"):
                subprocess.run(
                    [*self.ssh, "bash -s -- " + section],
                    input=(LIB / "editor/remote-diagnostics.sh").read_bytes(),
                )
            subprocess.run(
                [*self.ssh, "ps -o pid,ppid,args -A | grep -E 'codium|code|node|extension|server'"]
            )
            subprocess.run(
                [
                    *self.ssh,
                    r"""find /home/jailbox -maxdepth 8 \( -path '/home/jailbox/.vscode-server/*' -o -path '/home/jailbox/.vscodium-server/*' \) -type f \( -name '*.log' -o -name 'log.txt' \) -print -exec tail -160 {} \;""",
                ]
            )
        if self.name == "egress":
            subprocess.run(["podman", "logs", "--tail", "200", self.ctr + "-proxy"])
