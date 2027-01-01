"""Run the public CLI against real containers without a graphical editor."""

import argparse
import os
from pathlib import Path
import re
import shlex
import shutil
import socket
import subprocess
import sys
import tempfile
import time

import attachment
import egress
import session_environment
import resource_ledger as ledger
from runner_log import suite_directory
from stages import Pool, run_meta, cleanup, display
from image_stages import STAGES
from workspace import CLI, CORE, LIB, FIXTURES, Workspace, require_images

PORTS = dict(debian=24229, alpine=24230, fedora=24231, egress=24234)
POLICY = "GIT_RELAY=hold\nREADONLY_PATHS=protected-policy\nPROTECTION_ANCHORS=jailbox.conf,config/runtime.conf\n"
LAUNCH = [CLI, "--config", "config/runtime.conf"]
HEADLESS = [*LAUNCH, "--no-editor"]


def editors(folder):
    code = folder / "code"
    shutil.copy(FIXTURES / "headless_editor.py", code)
    code.chmod(0o755)
    (folder / "codium").symlink_to(code)


class Status:
    def __init__(self, project, logs):
        self.project = project
        self.logs = logs
        logs.mkdir(exist_ok=True)
        self.index = 0

    def __call__(self, expected):
        self.index += 1
        base = self.logs / f"{self.index}-{expected}"
        result = subprocess.run([CLI, "status"], cwd=self.project, capture_output=True)
        data = (expected + "\n").encode()
        for suffix, content in (
            (".expected", data),
            (".stdout", result.stdout),
            (".stderr", result.stderr),
        ):
            base.with_suffix(suffix).write_bytes(content)
        assert result.returncode == 0 and result.stdout == data, result


class Headless(Workspace):
    def fixture(self, tools):
        self.status = Status(self.root, self.logs / f"{self.name}.status")
        self.git_identity(
            self.logs / f"{self.name}.gitconfig", "Runtime Fixture", "runtime@example.invalid"
        )
        self.run("git", "init", "-q")
        self.run("git", "config", "user.name", "Local Fixture")
        self.run("git", "config", "user.email", "local@example.invalid")
        (self.root / "README.txt").write_text("initial\n")
        self.run("git", "add", "README.txt")
        self.run(
            "git",
            "-c",
            "user.name=jailbox-e2e",
            "-c",
            "user.email=jailbox-e2e@example.invalid",
            "commit",
            "-qm",
            "initial",
        )
        if self.name == "debian":
            self.inventory()
        for folder in ("config", "protected-policy", "linked-policy"):
            (self.root / folder).mkdir()
        (self.root / "linked-policy/file").write_text("protected target\n")
        (self.root / "protected-policy/target").symlink_to("../linked-policy")
        self.policy = self.root / "config/runtime.conf"
        settings = f"DEV_IMAGE={self.image}\n"
        if self.name == "debian":
            (self.root / "Containerfile").write_text(
                f"FROM {self.image}\nCOPY rebuild-payload /rebuild-payload\n"
            )
            (self.root / "rebuild-payload").write_text("initial\n")
            settings = "DEV_CONTAINERFILE=Containerfile\n"
        elif self.name == "egress":
            settings += f"EGRESS_ALLOW={','.join(attachment.EGRESS_HOSTS)}\n"
        self.policy.write_text(settings + POLICY)
        self.run(CLI, "init")
        self.run(
            "git", "add", "config/runtime.conf", "jailbox.conf", "linked-policy", "protected-policy"
        )
        self.run("git", "commit", "-qm", "launch inputs")
        (self.root / "README.txt").write_text("host edit\n")
        (self.root / "host-only").write_text("private\n")
        self.env.update(
            JAILBOX_E2E_PROJECT=str(self.root),
            JAILBOX_CONFIG_GIT_RELAY="hold",
            PATH=f"{tools}:{self.env['PATH']}",
        )
        self.settings = self.profile / "User/settings.json"
        self.filter = self.state / "tinyproxy-filter"

    def inventory(self):
        self.status("absent")
        for kind, suffixes in [
            ("container", ("", "-proxy")),
            ("network", ("-net", "-net-internal", "-net-external")),
            ("volume", ("-home",)),
        ]:
            for suffix in suffixes:
                name = self.ctr + suffix
                if kind == "container":
                    self.run(
                        "podman", "create", "--name", name, "--network", "none", self.image, "true"
                    )
                elif kind == "network":
                    self.run("podman", "network", "create", "--internal", name)
                else:
                    self.run("podman", "volume", "create", name)
                self.status("stopped")
                self.exists(kind, name, True)
                self.run("podman", kind, "rm", name)
                self.status("absent")
        tag = self.ctr + "-image"
        self.run("podman", "tag", self.image, tag)
        self.status("absent")
        self.exists("image", tag, True)
        self.run("podman", "image", "rm", tag)

    def port(self):
        mapping = self.run("podman", "port", self.ctr, "2222/tcp")
        match = re.fullmatch(r"127\.0\.0\.1:([1-9]\d{3,4})", mapping)
        assert match and 1024 <= int(match[1]) <= 65535, mapping
        port = match[1]
        assert (self.state / "ssh-port").read_text().strip() == port
        assert f"    Port {port}" in self.config.read_text().splitlines()
        public = (self.generation / "server/ssh_host_ed25519_key.pub").read_text().rstrip()
        assert (
            self.generation / "known_hosts"
        ).read_text().rstrip() == f"[localhost]:{port} {public}"
        return port

    def forwarding(self):
        port = PORTS[self.name]
        address = f"127.0.0.1:{port}:127.0.0.1:2222"
        command = ["ssh", "-F", self.config, "-o", "ExitOnForwardFailure=yes"]
        with subprocess.Popen([*command, "-N", "-L", address, self.ctr]) as child:
            try:
                for _ in range(20):
                    if child.poll() is not None:
                        raise RuntimeError("local forward exited")
                    try:
                        with socket.create_connection(("127.0.0.1", port), timeout=1) as client:
                            if client.recv(256).startswith(b"SSH-"):
                                break
                    except OSError:
                        pass
                    time.sleep(0.1)
                else:
                    raise RuntimeError("missing SSH banner on local forward")
            finally:
                child.terminate()
        result = subprocess.run(
            [*command, "-T", "-R", address, self.ctr, "true"], capture_output=True, timeout=15
        )
        assert result.returncode and b"remote port forwarding failed" in result.stderr, result
        self.stage.check(True, "local forwarding works and remote forwarding is refused")

    def sandbox(self, name, *args):
        self.remote(
            shlex.join(["bash", "-s", "--", *args]),
            input=(LIB / "sandbox" / f"check-{name}.sh").read_bytes(),
        )

    def temporary_files(self):
        # Check the actual memory budget and space left under Linux's tmpfs cap.
        limit, used, filesystem, blocks, unit = self.remote(
            "cat /sys/fs/cgroup/memory.max /sys/fs/cgroup/memory.current && "
            "stat -f -c '%T %a %S' /tmp"
        ).split()
        if not limit.isdecimal() or not used.isdecimal():
            raise RuntimeError("Cannot verify MEMORY_LIMIT for the /tmp write test")
        if filesystem != "tmpfs":
            raise AssertionError(f"Expected /tmp on tmpfs, found {filesystem}")
        size_mib = 513
        for budget, available in (
            ("MEMORY_LIMIT after current usage", int(limit) - int(used)),
            ("/tmp free space (normally half the machine's memory)", int(blocks) * int(unit)),
        ):
            if available < size_mib * 1024**2:
                raise RuntimeError(
                    f"The /tmp test needs {size_mib} MiB but {budget} leaves {available} bytes"
                )
        write = shlex.join(
            ["dd", "if=/dev/zero", "of=data", "bs=1M", f"count={size_mib}", "iflag=fullblock"]
        )
        self.remote(
            "dir=$(mktemp -d /tmp/jailbox.XXXXXXXX) && "
            """trap 'rm -rf "$dir"' EXIT && """
            f'cd "$dir" && {write} && rm data && cp /bin/true program && ./program'
        )
        self.stage.check(True, "/tmp holds more than 512 MiB and allows execution")

    def attach(self):
        if self.name == "debian":
            self.initial = self.port()
            self.temporary_files()
        self.status("running")
        self.remote(
            """shell=$(grep -m1 '^jailbox:' /etc/passwd | cut -d: -f7); test -x "$shell" && command -v bash >/dev/null"""
        )
        self.remote(
            'test -S /run/jailbox-forward.sock && test "$(command -v git)" -ef "$(cat /usr/local/lib/jailbox/image-git-path)" && git --version >/dev/null'
        )
        assert (self.state / "forwarding").exists()
        attachment.exercise(
            self.root, self.ctr, str(self.logs / f"{self.name}.shell"), self.name, self.image
        )
        if self.name != "alpine":
            session_environment.main(self.root, self.config, self.ctr, self.name)
        self.stage.check(True, "public exec, shell and SSH environment")
        self.forwarding()
        self.remote("""test ! -e "$HOME/.gitconfig" && test -w "$HOME" && cd /home/jailbox/project &&
! git config --local user.name && ! git config --local user.email &&
test ! -e host-only && test "$(cat README.txt)" = initial &&
echo edited > editor-write.txt && git add editor-write.txt &&
git -c user.name=Test -c user.email=test@example.invalid commit -qm local &&
printf changed > protected-policy/target/file && test "$(cat linked-policy/file)" = changed""")
        assert (self.root / "linked-policy/file").read_text() == "protected target\n"
        assert (self.root / "README.txt").read_text() == "host edit\n"
        assert not (self.root / "editor-write.txt").exists()
        for file in ("config/runtime.conf", "jailbox.conf"):
            original = (self.root / file).read_bytes()
            self.remote(
                f"cd /home/jailbox/project && chmod u+w {file} && echo DEV_IMAGE=attacker >> {file}"
            )
            assert (self.root / file).read_bytes() == original
        self.remote(
            'for file in "$HOME/.curlrc" "$HOME/.wgetrc"; do test ! -e "$file" && test ! -L "$file" || exit 1; done'
        )
        if self.name == "debian":
            self.remote(
                "curl -fsS --max-time 10 https://api.ipify.org >/dev/null && wget -qO- --tries=1 --timeout=10 https://api.ipify.org >/dev/null"
            )
        self.stage.check(
            not self.settings.exists(), "headless launch leaves editor settings absent"
        )

    def network(self):
        proxy = (self.logs / "egress.shell.proxy").read_text().strip()
        assert proxy
        self.remote('test -n "$HTTPS_PROXY"')
        self.sandbox("proxy-environment", proxy)
        rules = self.filter.read_text().splitlines()
        assert len(rules) == 6 and r"^example\.com:443$" in rules
        assert any(rule.endswith(r"ipify\.org:443$") for rule in rules)
        egress.verify_listener(self.ctr + "-proxy", proxy)
        try:
            egress.verify_filter(self.stage, self.ctr + "-proxy", self.image, self.state)
            egress.verify_capacity(self, proxy, LAUNCH)
            egress.verify(self.config, self.ctr)
        finally:
            print(rules)
            subprocess.run([*self.ssh, "env | grep -i proxy"])
            subprocess.run(
                [
                    "podman",
                    "exec",
                    self.ctr + "-proxy",
                    "wget",
                    "-qO-",
                    "--timeout=5",
                    "http://api.ipify.org",
                ]
            )
            subprocess.run(
                [*self.ssh, "curl -v --connect-timeout 5 --max-time 10 https://api.ipify.org"]
            )
            subprocess.run(["podman", "logs", self.ctr + "-proxy"])
        self.stage.check(True, "allowed requests succeed and network bypasses fail")

    def proxy_recovery(self):
        proxy = self.ctr + "-proxy"
        identity = "{{.Id}} {{.State.StartedAt}}"
        started = self.inspect(identity)
        edit = "/home/jailbox/project/pending-edit"
        self.remote(f"printf unsaved > {edit}")
        egress.exhaust_memory(self, proxy)
        assert self.inspect(identity) == started
        assert self.remote(f"cat {edit}") == "unsaved"
        egress.verify(self.config, self.ctr, stopped=True)

        log = self.logs / "egress.stopped.shell"
        self.run(
            sys.executable,
            LIB / "shell_terminal.py",
            "--cwd",
            self.root,
            "--output",
            log,
            "--expect",
            "refuse",
            "--",
            *LAUNCH,
            "shell",
        )
        diagnostics = [Path(str(log) + ".stderr").read_bytes()]
        for command, env in (
            ([*LAUNCH, "exec", "true"], self.env),
            (
                [CORE, "connection-info"],
                attachment.machine_environment(self.env, self.name, self.image),
            ),
        ):
            result = subprocess.run(
                command, cwd=self.root, env=env, capture_output=True, timeout=30
            )
            assert result.returncode and not result.stdout, result
            diagnostics.append(result.stderr)
        for message in diagnostics:
            assert re.search(rb"proxy is (exited|stopped).*Repeat your original launch", message), (
                message
            )

        self.run(*HEADLESS)
        assert self.inspect(identity) == started
        assert self.run(*LAUNCH, "exec", "cat", edit) == "unsaved"
        self.remote("curl -q -fsS --max-time 10 https://api.ipify.org >/dev/null")
        self.stage.check(True, "proxy memory exhaustion blocks egress and relaunch preserves work")

    def inspect(self, fmt="{{.Id}}"):
        return self.run("podman", "container", "inspect", self.ctr, "--format", fmt)

    def keys(self):
        return {p: p.read_bytes() for p in self.generation.rglob("*") if p.is_file()}

    def converge(self):
        self.identity = self.inspect()
        before = self.keys()
        self.remote('printf retained > "$HOME/retention-marker"')
        if self.name == "debian":
            args = self.inspect("{{range .Config.CreateCommand}}{{println .}}{{end}}").splitlines()
            for flag in (
                "run",
                "-d",
                "--read-only",
                "--cap-drop=ALL",
                "--security-opt=no-new-privileges",
                "--http-proxy=false",
                f"{self.generation}/server:/run/jailbox-sshd:ro,Z",
                f"{self.generation}/path-policy:/run/jailbox:ro,Z",
            ):
                assert flag in args, flag
            self.uid = self.remote("id -u")
            with (self.root / "Containerfile").open("a") as f:
                print(f"RUN useradd -m -u {self.uid} imageuser\nENV REBUILD_TEST=changed", file=f)
            (self.root / "rebuild-payload").write_text("changed\n")
        for resume in (False, True):
            preferences = self.name in ("debian", "egress")
            if preferences:
                link, file = (".curlrc", ".wgetrc") if resume else (".wgetrc", ".curlrc")
                self.remote(
                    f'cd "$HOME" && rm -f .curlrc .wgetrc && printf "%s" "# >>> jailbox managed proxy >>>" > {file} && ln -s {file} {link}'
                )
            if resume:
                self.run("podman", "stop", self.ctr)
                if self.name == "egress":
                    self.run("podman", "stop", self.ctr + "-proxy")
                self.status("stopped")
            self.run(*HEADLESS)
            assert self.inspect() == self.identity and before == self.keys()
            if preferences:
                self.run(
                    sys.executable,
                    LIB / "shell_terminal.py",
                    "--cwd",
                    self.root,
                    "--output",
                    self.logs / f"{self.name}.{link}.shell",
                    "--",
                    *LAUNCH,
                    "shell",
                )
                check = f'cd "$HOME" && test ! -L {file} && test "$(readlink {link})" = {file} && cat {file} && echo END'
                assert (
                    self.run(*LAUNCH, "exec", "sh", "-c", check)
                    == "# >>> jailbox managed proxy >>>END"
                )
            if resume and self.name == "egress":
                egress.verify_listener(
                    self.ctr + "-proxy", (self.logs / "egress.shell.proxy").read_text().strip()
                )
            if self.name == "debian":
                assert (
                    self.remote("cat /rebuild-payload") == "initial" and self.initial == self.port()
                )
            self.stage.check(
                True,
                "resume preserved SSH generation" if resume else "reuse preserved SSH generation",
            )
        assert self.remote('cat "$HOME/retention-marker"') == "retained"

    def refusals(self):
        digest = self.inspect('{{index .Config.Labels "jailbox.config-digest"}}')
        for value in ("", "invalid", digest + "\n"):
            network = self.ctr + "-net"
            self.run(
                "podman", "network", "create", "--label", "jailbox.config-digest=" + value, network
            )
            try:
                result = subprocess.run(HEADLESS, cwd=self.root, env=self.env, capture_output=True)
                assert result.returncode and re.search(
                    b"configuration digest|digest label", result.stdout + result.stderr
                ), result
                assert self.inspect() == self.identity
            finally:
                self.run("podman", "network", "rm", network)

    def stop(self):
        self.run(CLI, "stop")
        for name in (self.ctr, self.ctr + "-proxy"):
            self.exists("container", name, False)
        self.exists("volume", self.home, True)
        assert not self.generation.exists() and self.state.is_dir()
        for suffix in ("-net-internal", "-net-external") if self.name == "egress" else ("-net",):
            self.exists("network", self.ctr + suffix, False)
        self.run(CLI, "stop")
        self.stage.check(True, "stop removes containers, networks and credentials and retains home")

    def relaunch(self):
        command = LAUNCH
        if self.name == "egress":
            self.policy.write_text(
                f"DEV_IMAGE={self.image}\nEDITOR=codium\nEGRESS_ALLOW=example.com\n" + POLICY
            )
        if self.name == "debian":
            port = self.state / "ssh-port"
            assert port.read_text().strip() == self.initial
            command = [sys.executable, FIXTURES / "hold_loopback_port.py", port, *LAUNCH]
        result = subprocess.run(
            command,
            cwd=self.root,
            env=self.env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        print(result.stdout)
        result.check_returncode()
        assert "stub: editor called" in result.stdout
        assert "Warning: image has " not in result.stdout
        assert "does not support Alpine musl" not in result.stdout
        assert "could not identify the image's C library" not in result.stdout
        assert self.remote('cat "$HOME/retention-marker"') == "retained"
        if self.name == "debian":
            new = self.port()
            held = re.fullmatch(
                r"Busy-port fixture holds SSH port (\d+)", result.stdout.splitlines()[0]
            )[1]
            assert (
                held != new
                and f"Note: local SSH port {held} is in use; using {new} instead."
                in result.stdout.splitlines()
            )
            assert self.remote("cat /rebuild-payload") == "changed"
            assert self.run("podman", "exec", self.ctr, "printenv", "REBUILD_TEST") == "changed"
            assert self.remote("id -u") != self.uid and self.remote("id -u imageuser") == self.uid
            self.remote(
                'printf updated >> "$HOME/retention-marker" && test "$(cat "$HOME/retention-marker")" = retainedupdated && touch /home/jailbox/project/remapped-owner'
            )
            owner = (self.state / "git-relay/clone/remapped-owner").stat()
            assert (owner.st_uid, owner.st_gid) == (os.getuid(), os.getgid())
        assert '"remote.SSH.configFile"' in self.settings.read_text()
        if self.name == "egress":
            assert {
                r"^example\.com:443$",
                r"^github\.com:443$",
                r"^release-assets\.githubusercontent\.com:443$",
            } <= set(self.filter.read_text().splitlines())
            with self.stage.phase("frontend-attachment"):
                attachment.exercise(
                    self.root, self.ctr, str(self.logs / "egress.frontend"), "frontend", self.image
                )
        before = self.inspect()
        if self.name == "debian":
            self.old_editor_image()
        else:
            self.run(*LAUNCH)
        assert before == self.inspect()
        self.run(CLI, "stop")
        self.stage.check(True, "frontend relaunch and reuse")

    def old_editor_image(self):
        # Reuse the normal launch. Ubuntu 18.04 has glibc 2.27 but its SSH
        # server predates SetEnv. Only the advisory probe needs the old image.
        image = "docker.io/library/ubuntu:18.04"
        name = self.ctr + "-old"
        ledger.record(self.stage.ledger, [("container", name)])
        with tempfile.TemporaryDirectory() as tools:
            ssh = Path(tools) / "ssh"
            shutil.copyfile(FIXTURES / "old_image_ssh.py", ssh)
            ssh.chmod(0o700)
            env = dict(
                self.env,
                PATH=f"{tools}:{self.env['PATH']}",
                REAL_SSH=shutil.which("ssh"),
                OLD_CONTAINER=name,
            )
            # Keep startup and removal outside the editor probe's SSH timeout.
            self.run(
                "podman",
                "run",
                "-d",
                "--name",
                name,
                "--network=none",
                "--read-only",
                "--cap-drop=ALL",
                "--security-opt=no-new-privileges",
                "--http-proxy=false",
                "--user=65534:65534",
                image,
                "sleep",
                "infinity",
            )
            try:
                result = subprocess.run(
                    LAUNCH,
                    cwd=self.root,
                    env=env,
                    stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT,
                    text=True,
                )
                print(result.stdout)
                result.check_returncode()
                assert result.stdout.index("Warning: image has glibc 2.27") < result.stdout.index(
                    "stub: editor called"
                )
            finally:
                with cleanup():
                    self.run("podman", "rm", "-f", "--time", "0", name)

    def lifecycle(self):
        self.run(CORE, "--clean")
        self.status("absent")
        (self.root / "Containerfile.home").write_text(f"FROM {self.image}\n")
        env = dict(
            self.env,
            JAILBOX_CONFIG_DEV_CONTAINERFILE="Containerfile.home",
            JAILBOX_CONFIG_EPHEMERAL_HOME="true",
        )
        self.run(CORE, "up", env=env)
        assert (
            self.run(
                "podman",
                "volume",
                "inspect",
                self.home,
                "--format",
                '{{index .Labels "jailbox.ephemeral-home"}}',
            )
            == "true"
        )
        before = self.keys()
        self.remote('printf retained > "$HOME/ephemeral-marker"')
        self.run("podman", "stop", self.ctr)
        self.run(CORE, "up", env=env)
        assert before == self.keys() and self.remote('cat "$HOME/ephemeral-marker"') == "retained"
        self.run(CLI, "stop")
        self.exists("volume", self.home, False)
        self.status("absent")
        self.run(CORE, "--clean")
        self.status("absent")
        for suffix in ("-dev", "-image", "-proxy"):
            self.exists("image", self.ctr + suffix, False)
        self.exists("image", self.image, True)
        self.stage.check(True, "ephemeral resume, stop and exact image cleanup")

    def setup(self):
        for src, dest in [("setup.sh", "setup-home.sh"), ("provider.sh", "setup-input.sh")]:
            shutil.copy(FIXTURES / "home-setup" / src, self.root / dest)
            (self.root / dest).chmod(0o755)
        (self.root / "setup.conf").write_text(
            f"DEV_IMAGE={self.image}\nGIT_RELAY=hold\nEPHEMERAL_HOME=false\nHOME_SETUP_SCRIPT=setup-home.sh\nSETUP_INPUT_SCRIPT=setup-input.sh\nEGRESS_ALLOW=example.com\n"
        )
        env = dict(self.env, JAILBOX_TEST_SETUP_HOST_SESSION="host-only")
        for mode in ("file", "machine"):
            base = self.logs / f"egress.home-setup.{mode}"
            command = [CLI, "--config", "setup.conf", "--no-editor"]
            if mode == "machine":
                env.update(
                    JAILBOX_CONFIG_DEV_IMAGE=self.image,
                    JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com",
                    JAILBOX_CONFIG_HOME_SETUP_SCRIPT="setup-home.sh",
                    JAILBOX_CONFIG_SETUP_INPUT_SCRIPT="setup-input.sh",
                )
                command = [CORE, "up"]
            result = subprocess.run(
                command,
                cwd=self.root,
                env=env,
                input=b"yes\n" if mode == "file" else b"",
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
            )
            base.write_bytes(result.stdout)
            result.check_returncode()
            self.remote(
                "cmp - /home/jailbox/setup-input", input=b"test-home-setup-private-input\0\xff\n\n"
            )
            for suffix, args in [
                ("containers", ["container", "inspect", self.ctr, self.ctr + "-proxy"]),
                ("volume", ["volume", "inspect", self.home]),
            ]:
                path = Path(f"{base}.{suffix}")
                path.write_text(self.run("podman", *args))
                assert b"test-home-setup-private-input" not in path.read_bytes()
            assert b"test-home-setup-private-input" not in result.stdout
            if mode == "file":
                self.run(CORE, "reset")
                self.status("absent")
            else:
                (self.root / "setup-input.sh").rename(self.root / "setup-input.renamed")
                script = self.root / "setup-home.sh"
                script.write_text("edited without a shebang\n")
                script.chmod(0o644)
                with (self.logs / "egress.home-setup.connection").open("wb") as f:
                    subprocess.run(
                        [CORE, "connection-info"], cwd=self.root, env=env, stdout=f, check=True
                    )
                self.run(CLI, "stop")
            self.stage.check(True, mode + " setup input stays private")


def exercise(stage, tools):
    case = Headless(stage, "e2e")
    try:
        with stage.phase("fixture"):
            case.fixture(tools)
        with stage.phase("initial-launch"):
            print(
                case.run(
                    *HEADLESS, env=dict(case.env, JAILBOX_E2E_REJECT_EDITOR="1"), input=b"yes\n"
                )
            )
        with stage.phase("attachment-checks"):
            case.attach()
        with stage.phase("network-checks"):
            if case.name == "egress":
                case.network()
                case.proxy_recovery()
        with stage.phase("convergence"):
            case.converge()
        if case.name == "egress":
            with stage.phase("digest-refusals"):
                case.refusals()
        with stage.phase("stop"):
            case.stop()
        with stage.phase("frontend-relaunch"):
            case.relaunch()
        with stage.phase("home-lifecycle"):
            case.lifecycle()
        if case.name == "egress":
            with stage.phase("home-setup"):
                case.setup()
    finally:
        with cleanup(), stage.phase("cleanup"):
            case.cleanup()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stages", nargs="*")
    names = parser.parse_args().stages or STAGES
    if set(names) - set(STAGES):
        parser.error("unknown stage")
    require_images(names)
    logs = suite_directory("runtime", "headless")
    run_meta(logs)
    path = ledger.begin("e2e")
    with tempfile.TemporaryDirectory() as folder:
        editors(Path(folder))
        pool = Pool("runtime", os.getenv("JAILBOX_TEST_GATE", "runtime"), logs, names, path=path)
        try:
            status = pool.run(folder)
        finally:
            with cleanup():
                ledger.sweep(path, runner=os.getpid(), label="headless")
    print(f"Results: {pool.passed} passed, {pool.failed} failed\nFull logs: {display(logs)}")
    for name in pool.failures:
        print(display(logs / f"{name}.log"))
    return status
