"""Real SSH reconnection cases, run as fixed jobs of the lifecycle matrix."""

from contextlib import contextmanager
import os
from pathlib import Path
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time

from process_identity import running_identity


WORKTREE = Path(__file__).resolve().parents[2]
FIXTURES = WORKTREE / "tests/fixtures"
SANDBOX = "/home/jailbox/project"


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


def wait_for(observe, failure, timeout=20):
    deadline = time.monotonic() + timeout
    while True:
        result = observe()
        if result:
            return result
        require(time.monotonic() < deadline, failure)
        time.sleep(0.05)


class Reconnection:
    def __init__(self, work, cli, project, prefix, state, env=None):
        self.register = None
        if env is None and os.environ.get("LIFECYCLE_POOL_LEDGER"):
            from lifecycle.processes import registration

            self.register = registration(Path(os.environ["LIFECYCLE_POOL_LEDGER"]))
        self.work = work
        self.cli = cli
        self.project = project
        self.prefix = prefix
        self.state = state
        self.destination = project.parent / "relay-upstream.git"
        self.bin = work / "bin"
        self.bin.mkdir(mode=0o700)
        self.bin.chmod(0o700)
        if env is None:
            env = os.environ
            self.podman_path = Path(env["LIFECYCLE_REAL_BIN"]) / "podman"
            tools = ("podman", "ssh", "upload-pack")
        else:
            # The Fedora relay case has its own isolated Podman environment.
            tools = ("ssh",)
            self.podman_path = Path(shutil.which("podman", path=env["PATH"]))
            real = Path(shutil.which("ssh", path=env["PATH"])).parent
            env = dict(env, LIFECYCLE_REAL_BIN=str(real))
        for name in tools:
            (self.bin / name).symlink_to(FIXTURES / "reconnection/tool.py")
        self.env = dict(env, PATH=f"{self.bin}:{env['PATH']}", MATRIX_RECONNECT=str(work))

    def run(self, *args, success=True, timeout=30):
        print(f"$ {shlex.join(map(str, args))}", flush=True)
        result = subprocess.run(
            args,
            cwd=self.project,
            preexec_fn=self.register,
            env=self.env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
            errors="replace",
            timeout=timeout,
            check=False,
        )
        print(result.stdout, end="", flush=True)
        if success is not None:
            require((result.returncode == 0) == success, f"unexpected exit {result.returncode}")
        return result

    def jailbox(self, *args, **kwargs):
        return self.run(self.cli, *args, **kwargs)

    def podman(self, *args, **kwargs):
        return self.run(self.podman_path, *args, **kwargs)

    def sandbox(self, *args, **kwargs):
        # Observe requests from an already open sandbox while public attachment
        # correctly refuses. Use public exec for transfers and recovery checks.
        return self.podman("exec", "-w", SANDBOX, self.prefix, *args, **kwargs)

    @contextmanager
    def request(self, *args):
        print(f"$ {shlex.join(map(str, (self.cli, 'exec', *args)))} (background)", flush=True)
        with (
            tempfile.TemporaryFile() as output,
            subprocess.Popen(
                (self.cli, "exec", *args),
                cwd=self.project,
                preexec_fn=self.register,
                env=self.env,
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=subprocess.STDOUT,
            ) as process,
        ):
            try:
                yield process
            finally:
                if process.poll() is None:
                    process.kill()
                    process.wait(timeout=5)
                output.seek(0)
                text = output.read().decode(errors="replace")
                print(text, end="", flush=True)
                self.interrupted_output = text

    def set(self, name, value):
        (self.work / name).write_text(value)
        (self.work / name).chmod(0o600)

    def records(self, name):
        try:
            return [line.split() for line in (self.work / name).read_text().splitlines()]
        except FileNotFoundError:
            return []

    def launch(self):
        self.jailbox("up", timeout=180)
        return self.tunnel()

    def tunnel(self):
        pid, parent, _ = self.records("tunnels")[-1]
        start = running_identity(int(parent))
        require(start is not None and running_identity(int(pid)) is not None, "missing tunnel")
        return int(pid), (int(parent), start)

    def generation(self):
        return (self.state / "ssh-generation/container-id").read_text().strip()

    def container_start(self):
        return self.podman(
            "container", "inspect", self.prefix, "--format", "{{.Id}} {{.State.StartedAt}}"
        ).stdout.strip()

    def disconnected(self, *args):
        response = self.sandbox(*args, success=False, timeout=8).stdout
        guidance = (
            "may be reconnecting",
            "jailbox stop",
            "original launch",
            "--config",
            "matching machine environment",
        )
        for part in ("service unavailable", "deletes ephemeral homes", *guidance):
            require(part in response, f"missing disconnected request guidance: {part}")
        response = self.jailbox("exec", "true", success=False, timeout=8).stdout
        for part in ("preserves the persistent home", *guidance):
            require(part in response, f"missing disconnected attachment guidance: {part}")

    def recover(self, old_pid, service, generation, container):
        self.set("ssh-mode", "")

        # Observe through the public readiness path without launching. Its live
        # proof must traverse the new tunnel to the original service.
        def ready():
            if self.records("tunnels")[-1][0] == str(old_pid):
                return False
            return self.jailbox("exec", "true", success=None, timeout=8).returncode == 0

        wait_for(ready, "public attachment did not recover")
        pid, current = self.tunnel()
        require(pid != old_pid and current == service, "recovery replaced the host service")
        require(self.generation() == generation, "recovery replaced the container")
        require(self.container_start() == container, "recovery restarted the container")

    def drop(self):
        pid, service = self.tunnel()
        container = self.container_start()
        self.set("ssh-mode", "fail")
        os.kill(pid, signal.SIGKILL)
        wait_for(lambda: running_identity(pid) is None, "original SSH tunnel survived")
        return pid, service, self.generation(), container

    def ref(self, name, success=True):
        return self.run(
            "git", "--git-dir", self.destination, "rev-parse", "--verify", name, success=success
        ).stdout.strip()


def relay(case, mode):
    if mode == "hold":
        case.env.update(
            JAILBOX_CONFIG_GIT_RELAY_PROJECT_CONFIG="true",
            GIT_CONFIG_COUNT="1",
            GIT_CONFIG_KEY_0="remote.origin.uploadpack",
            GIT_CONFIG_VALUE_0=str(case.bin / "upload-pack"),
        )
    case.launch()
    if mode == "hold":
        case.jailbox("exec", "git", "fetch", "origin")
    commit = (
        "git",
        "-c",
        "user.name=Reconnect",
        "-c",
        "user.email=retry@example.invalid",
        "commit",
        "--allow-empty",
        "-qm",
        "retry after reconnection",
    )
    version = case.sandbox("git", "--version").stdout.split()[2]
    hooks = tuple(map(int, version.split(".")[:2])) >= (2, 54)
    refs = ("git", "--git-dir", case.destination, "show-ref")
    original = case.run(*refs).stdout
    # Drop an idle tunnel and show both types of callers fail promptly.
    idle = case.drop()
    case.disconnected("git", "fetch", "origin")
    case.disconnected("git", "push", "jailbox-check", "HEAD")
    if hooks:
        case.sandbox(*commit, success=False)
    case.recover(*idle)
    case.jailbox("exec", *commit)
    case.jailbox("exec", "git", "push", "jailbox-check", "HEAD")
    require(case.run(*refs).stdout == original, "retry published to the upstream")

    case.jailbox("exec", "git", "fetch", "origin")

    if mode == "hold":
        branch = "refs/heads/reconnect-fetch"
        case.run("git", "push", "origin", f"HEAD:{branch}")
        # An ordinary host push updates the host's tracking ref only.
        case.set("block-upload", "blocked")
        transfer = ("git", "fetch", "origin")
        record = case.work / "uploads"
    else:
        branch = "refs/heads/reconnect-push"
        hook = case.destination / "hooks/pre-receive"
        shutil.copyfile(FIXTURES / "relay/block-receive.py", hook)
        hook.chmod(0o700)
        record = hook.with_name("transfer.pid")
        transfer = ("git", "push", "origin", f"HEAD:{branch}")

    with case.request(*transfer) as request:
        pids = wait_for(
            lambda: record.read_text().split() if record.exists() else None,
            "transfer did not reach the blocking upstream process",
        )
        identities = [(int(pid), running_identity(int(pid))) for pid in pids]
        require(all(start for _, start in identities), "upstream process already exited")
        interrupted = case.drop()
        require(request.wait(timeout=10) != 0, "interrupted transfer reported success")
        wait_for(
            lambda: all(running_identity(pid) != start for pid, start in identities),
            "interrupted upstream transfer survived",
        )
    require("outcome is unknown" in case.interrupted_output.lower(), "missing unknown outcome")
    if mode == "hold":
        (case.work / "block-upload").unlink()
        tracking = "refs/remotes/origin/reconnect-fetch"
        case.sandbox("git", "rev-parse", "--verify", tracking, success=False)
    else:
        hook.unlink()
        case.ref(branch, success=False)
    case.recover(*interrupted)
    case.jailbox("exec", *transfer)
    if mode == "hold":
        tip = case.jailbox("exec", "git", "rev-parse", tracking).stdout.strip()
        require(tip == case.ref(branch), "retried fetch did not reach the destination")
        refusal = case.jailbox("exec", "git", "push", "origin", "HEAD", success=False)
        require("GIT_RELAY=hold refuses pushes" in refusal.stdout, "hold policy changed")
    else:
        tip = case.jailbox("exec", "git", "rev-parse", "HEAD").stdout.strip()
        require(tip == case.ref(branch), "retried push did not reach the destination")
    case.jailbox("--clean")


def lifecycle(case):
    _, service = case.launch()
    dropped = case.drop()
    generation = dropped[2]
    attempts = wait_for(
        lambda: rows if len(rows := case.records("tunnels")) >= 7 else None,
        "retrying service did not keep attempting SSH",
        timeout=35,
    )[1:7]
    delays = [float(after[2]) - float(before[2]) for before, after in zip(attempts, attempts[1:])]
    require(
        all(actual >= minimum for actual, minimum in zip(delays, (0.4, 0.9, 1.8, 3.8, 3.8))),
        f"retries did not back off to a steady limit: {delays}",
    )
    log = case.state / "forwarding/ssh.log"

    def logged_failures():
        return log.read_text().count("fixture SSH connection failed")

    require(logged_failures() == 1, "first outage did not log exactly one SSH failure")
    case.recover(*dropped)
    case.drop()
    wait_for(lambda: logged_failures() >= 2, "second outage did not log its first SSH failure")
    case.set("engine-mode", "fail")
    case.podman("stop", generation)
    inspected = len(case.records("inspections"))
    wait_for(
        lambda: len(case.records("inspections")) >= inspected + 2,
        "inspection failure ended retries",
    )
    require(running_identity(service[0]) == service[1], "inspection failure retired service")
    require(logged_failures() == 2, "second outage repeatedly logged SSH failures")
    case.set("engine-mode", "")
    wait_for(lambda: running_identity(service[0]) != service[1], "exited container kept retrying")

    case.set("ssh-mode", "")
    _, service = case.launch()  # Jailbox can resume the existing relay container.
    require(case.generation() == generation, "resume changed container")
    case.set("engine-mode", "fail")
    case.drop()
    case.podman("rm", "-f", generation)
    replacement = case.podman(
        "run",
        "-d",
        "--pull=never",
        "--name",
        case.prefix,
        "--entrypoint",
        "/bin/sleep",
        case.env["JAILBOX_CONFIG_DEV_IMAGE"],
        "60",
    ).stdout.strip()
    require(replacement != generation, "fixture did not replace the container")
    attempts = len(case.records("tunnels"))
    case.set("engine-mode", "")
    case.set("ssh-mode", "")
    wait_for(
        lambda: running_identity(service[0]) != service[1], "replacement kept old service alive"
    )
    require(len(case.records("tunnels")) == attempts, "old service attempted SSH into replacement")
    require(
        {row[0] for row in case.records("inspections")} == {generation},
        "retries used a mutable identity",
    )
    case.jailbox("stop")

    for action, mode, log, column in (
        ("stop", "engine-mode", "inspections", 1),
        ("up", "engine-mode", "inspections", 1),
        ("--clean", "ssh-mode", "tunnels", 0),
    ):
        if action == "--clean":
            pid, service = case.tunnel()  # The preceding up resumed it.
        else:
            pid, service = case.launch()
        offsets = len(case.records(log))
        case.set(mode, "stall")
        os.kill(pid, signal.SIGKILL)
        attempts = wait_for(
            lambda: rows if len(rows := case.records(log)) > offsets else None,
            f"{mode} did not stall",
        )
        waiting = int(attempts[offsets][column])
        started = running_identity(waiting)
        require(started is not None, f"{mode} already exited")
        if action == "up":
            case.podman("stop", "--time", "0", case.generation())
        case.jailbox(action, timeout=12)
        require(running_identity(waiting) != started, f"{action} left the attempt running")
        require(running_identity(service[0]) != service[1], f"{action} left the service running")
        if action == "up":
            require(case.tunnel()[1] != service, "up did not replace the previous service")
        else:
            require(not (case.state / "forwarding").exists(), f"{action} left forwarding state")
        case.set(mode, "")


def main():
    mode, work, cli, project, prefix, state = sys.argv[1:]
    case = Reconnection(Path(work), Path(cli), Path(project), prefix, Path(state))
    if mode == "lifecycle":
        lifecycle(case)
    else:
        relay(case, mode)


if __name__ == "__main__":
    main()
