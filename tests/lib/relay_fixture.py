"""Operation-owned host environment and local Git server fixtures for relay tests."""

import base64
import hashlib
import json
from dataclasses import dataclass
import os
from pathlib import Path
import re
import secrets
import shlex
import shutil
import signal
import socket
import ssl
import subprocess
import time


ROOT = Path(__file__).resolve().parents[2]
FIXTURES = ROOT / "tests/fixtures/relay"
DEV_IMAGE = "jailbox-test-debian"
IMAGES = {name: f"localhost/jailbox-relay-{name}" for name in ("ssh", "https")}
SIGNALS = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)


class FixtureError(RuntimeError):
    pass


class Interrupted(FixtureError):
    def __init__(self, signum):
        super().__init__(f"interrupted by signal {signum}")
        self.status = 128 + signum


@dataclass(frozen=True)
class ServerRepository:
    transport: str
    path: str
    url: str


def directory(path, mode=0o700):
    path.mkdir(mode=mode)
    path.chmod(mode)
    return path


def write_file(path, text, mode=0o600):
    # The fixture tree is private. Create credentials with their final mode,
    # rather than briefly exposing them under a permissive umask.
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, mode)
    with os.fdopen(fd, "w", encoding="utf-8") as stream:
        os.fchmod(stream.fileno(), mode)
        stream.write(text)
    return path


def isolated_environment(original, root):
    """Allow only execution/logging inputs; never inherit authentication or policy."""
    env = {
        key: original[key]
        for key in ("PATH", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "USER", "LOGNAME", "GITHUB_ACTIONS")
        if key in original
    }
    # Nested wrapper preparation must log in the enclosing gate's run.
    for key in (
        "JAILBOX_TEST_RUN_DIR",
        "JAILBOX_TEST_RUN_REPOSITORY",
        "JAILBOX_TEST_GATE",
        "JAILBOX_TEST_LOG_ROOT",
        "JAILBOX_TEST_LOG_ACTIVE",
        "JAILBOX_TEST_LOG_SCRIPT",
        "JAILBOX_TEST_PROGRESS_TERMINAL",
        "JAILBOX_TEST_JOB_LIMIT",
    ):
        if key in original:
            env[key] = original[key]
    env.update(
        {
            "HOME": str(root / "home"),
            "XDG_CONFIG_HOME": str(root / "config"),
            "XDG_DATA_HOME": str(root / "data"),
            "XDG_CACHE_HOME": str(root / "cache"),
            "XDG_STATE_HOME": str(root / "state"),
            "XDG_RUNTIME_DIR": str(root / "runtime"),
            "TMPDIR": str(root / "tmp"),
            "PATH": str(root / "bin") + os.pathsep + original.get("PATH", os.defpath),
            "GIT_CONFIG_GLOBAL": str(root / "gitconfig"),
            "GIT_CONFIG_NOSYSTEM": "1",
            "GIT_CONFIG_SYSTEM": os.devnull,
            "GIT_TERMINAL_PROMPT": "0",
            # No askpass programs: a prompt from jailbox's own transfers must
            # surface as a terminal-prompt failure, not be hidden by /bin/false.
            "SSH_ASKPASS_REQUIRE": "never",
            "GIT_CEILING_DIRECTORIES": str(root),
            "GIT_TEMPLATE_DIR": str(root / "git-template"),
            "LC_ALL": "C",
            "JAILBOX_INSTALL_DIR": str(root / "install/jailbox"),
            "JAILBOX_BIN_DIR": str(root / "bin"),
            "SSH_AUTH_SOCK": str(root / "agent" / "socket"),
            "JAILBOX_TEST_GATE": "relay",
        }
    )
    return env


def podman_environment(original):
    # Podman's rootless storage and runtime paths are resolved using these
    # values. Restore them *only* in the Podman child, not in host Git, SSH or
    # jailbox. Remote Podman endpoints are deliberately not inherited: this
    # gate needs actual loopback ports and local bind mounts.
    exact = {
        "PATH",
        "HOME",
        "USER",
        "LOGNAME",
        "TMPDIR",
        "LANG",
        "LC_ALL",
        "LC_CTYPE",
        "DBUS_SESSION_BUS_ADDRESS",
        "XDG_RUNTIME_DIR",
        "XDG_CONFIG_HOME",
        "XDG_DATA_HOME",
        "XDG_CACHE_HOME",
        "XDG_STATE_HOME",
        "CONTAINERS_CONF",
        "CONTAINERS_CONF_OVERRIDE",
        "CONTAINERS_STORAGE_CONF",
        "CONTAINERS_REGISTRIES_CONF",
        "CONTAINERS_REGISTRIES_CONF_DIR",
    }
    return {key: value for key, value in original.items() if key in exact}


class RelayFixture:
    """Own one run; only its exact names may be cleaned up."""

    def __init__(self, log_dir, original):
        self.log_dir = log_dir
        self.original = original
        self.token = secrets.token_hex(8)
        # Keep Unix socket paths short, even on CI with a long checkout path.
        self.root = Path("/tmp") / f"jailbox-e2e-relay-{self.token}"
        self.env = isolated_environment(original, self.root)
        self.ledger = log_dir / "resources.jsonl"
        self.commands_log = log_dir / "commands.log"
        self.resources = []
        self.projects = []
        self.server_names = []
        self.agent = None
        self.root_created = False
        self.interruption = 0
        self.cleaning = False
        self.secrets = []
        self.audit_auth = False
        self.ssh_url = None
        self.https_url = None
        self.password = secrets.token_hex(24)
        self.secrets.extend(
            [self.password, base64.b64encode(f"fixture:{self.password}".encode()).decode()]
        )
        self.store = self.root / "credentials"
        self.ssh_dir = self.root / "ssh-server"
        self.tls_dir = self.root / "https-server"

    def remember_private_key(self, path):
        # Compare actual disposable key material, without ever printing it.
        self.secrets.extend(
            line
            for line in path.read_text().splitlines()
            if len(line) > 20 and not line.startswith("-----")
        )

    def auth_markers(self):
        return [
            *self.secrets,
            self.env["SSH_AUTH_SOCK"],
            str(self.store),
            str(self.root / "ca.crt"),
            str(self.root / "home/.ssh/config"),
            str(self.root / "client-key"),
            str(self.ssh_dir / "host-key"),
            str(self.tls_dir / "server.key"),
            str(self.root / "conditional-credentials"),
            str(self.root / "gitconfig"),
            str(self.root / "conditional.gitconfig"),
            str(self.root / "home/.ssh/known_hosts"),
            str(self.root / "ca.key"),
            str(self.ssh_dir / "authorized_keys"),
        ]

    def check_auth_output(self, output):
        data = output if isinstance(output, bytes) else output.encode(errors="replace")
        if any(marker.encode() in data for marker in self.auth_markers() if marker):
            raise FixtureError(
                "fixture authentication material appeared in product output (details withheld)"
            )

    def check_product_logs(self):
        state = self.root / "state" / "jailbox" / "projects"
        for pattern in ("*.log", "policy-matches.csv"):
            for path in state.rglob(pattern):
                if path.is_file() and not path.is_symlink():
                    self.check_auth_output(path.read_bytes())

    def interrupted(self, signum, _frame):
        self.interruption = self.interruption or signum

    def check_interruption(self):
        if self.interruption and not self.cleaning:
            raise Interrupted(self.interruption)

    def log(self, text):
        # Never publish authentication material, including unexpected PEM
        # output. Commands receive secrets by files, not argument or URL.
        text = re.sub(
            r"-----BEGIN [^-\n]*PRIVATE KEY-----.*?(?:-----END [^-\n]*PRIVATE KEY-----|\Z)",
            "[private key redacted]",
            str(text),
            flags=re.DOTALL,
        )
        for secret in self.auth_markers():
            text = text.replace(secret, "[credential redacted]")
        text = text.replace(str(ROOT) + "/", "").replace(str(ROOT), ".")
        warning = None
        try:
            with self.commands_log.open("a", encoding="utf-8") as stream:
                stream.write(text.rstrip() + "\n")
        except OSError as error:
            # The enclosing gate captures stdout too. Do not let a broken
            # diagnostic file prevent resource rollback.
            warning = f"Could not write relay command log: {error}"
        try:
            print(text.rstrip(), flush=True)
            if warning:
                print(warning, flush=True)
        except OSError:
            # Cancellation can also close the enclosing logger's pipe.
            pass

    def record(self, kind, name):
        # Retain exact names outside the disposable directory, even if killed
        # between a creation and cleanup. No credentials go into the ledger.
        with self.ledger.open("a", encoding="utf-8") as stream:
            stream.write(json.dumps({"kind": kind, "name": str(name)}) + "\n")
            stream.flush()
            os.fsync(stream.fileno())

    def setup(self):
        write_file(self.commands_log, "")
        write_file(self.ledger, "")
        self.record("directory", self.root)
        self.root.mkdir(mode=0o700)
        self.root_created = True
        self.root.chmod(0o700)
        for name in (
            "home",
            "config",
            "data",
            "cache",
            "state",
            "runtime",
            "tmp",
            "bin",
            "git-template",
            "agent",
            "port-claims",
        ):
            directory(self.root / name)
        directory(self.root / "home/.ssh")
        write_file(self.root / "gitconfig", "")
        # Keep the wrapper outside the project so the product's host executable
        # lookup cannot select a sandbox-writable program.
        executable = shutil.which("podman", path=self.original.get("PATH", os.defpath))
        if not executable:
            raise FixtureError("local Podman executable is required")
        shim = self.root / "bin/podman"
        shutil.copyfile(FIXTURES / "podman.py", shim)
        shim.chmod(0o700)
        podman_env = podman_environment(self.original)
        podman_env["REGISTRY_AUTH_FILE"] = str(
            write_file(self.root / "registry-auth.json", '{"auths":{}}\n')
        )
        write_file(
            shim.with_name("podman-settings.json"),
            json.dumps(
                {
                    "executable": str(Path(executable).resolve()),
                    "environment": podman_env,
                }
            ),
        )
        self.git_config("user.name", "Relay fixture")
        self.git_config("user.email", "relay-fixture@example.invalid")
        self.git_config("core.excludesFile", os.devnull)
        self.git_config("http.sslVerify", "true")

    def run(
        self,
        *args,
        cwd=None,
        env=None,
        timeout=120,
        check=True,
        umask=-1,
        binary=False,
        input_text=None,
        audit=False,
    ):
        self.check_interruption()
        argv = [str(arg) for arg in args]
        self.log(f"$ {shlex.join(argv)} (cwd: {cwd or self.root})")
        start = time.monotonic()
        process = subprocess.Popen(
            argv,
            cwd=cwd or self.root,
            env=self.env if env is None else env,
            stdin=subprocess.PIPE if input_text is not None else subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=not binary,
            errors=None if binary else "replace",
            start_new_session=True,
            umask=umask,
        )
        deadline = start + timeout
        try:
            while True:
                self.check_interruption()
                remaining = deadline - time.monotonic()
                if remaining <= 0:
                    raise FixtureError(f"command timed out after {timeout}s: {argv[0]}")
                try:
                    # communicate retains partially sent input on timeout.
                    pending, input_text = input_text, None
                    stdout, stderr = process.communicate(
                        input=pending, timeout=min(0.25, remaining)
                    )
                    break
                except subprocess.TimeoutExpired:
                    continue
        except BaseException:
            # Let the wrapper runner and jailbox perform their normal rollback
            # before removing resources they may still be using.
            try:
                try:
                    os.killpg(process.pid, signal.SIGTERM)
                except ProcessLookupError:
                    pass
                try:
                    stdout, stderr = process.communicate(timeout=15)
                except subprocess.TimeoutExpired:
                    try:
                        os.killpg(process.pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                    try:
                        stdout, stderr = process.communicate(timeout=5)
                    except subprocess.TimeoutExpired as error:
                        # A detached descendant may retain a pipe after the
                        # process group is gone. Do not wait indefinitely.
                        process.stdout.close()
                        process.stderr.close()
                        process.wait(timeout=5)
                        stdout = error.output or b""
                        stderr = error.stderr or b""
                        if not binary:
                            stdout, stderr = (
                                stdout.decode(errors="replace"),
                                stderr.decode(errors="replace"),
                            )
                if audit:
                    self.check_auth_output(stdout)
                    self.check_auth_output(stderr)
                self.command_result(process.returncode, stdout, stderr, start, binary)
            except Exception as error:
                self.log(f"Could not finish interrupted command cleanup: {error}")
            raise
        if audit:
            try:
                self.check_auth_output(stdout)
                self.check_auth_output(stderr)
            except FixtureError:
                self.log(f"exit {process.returncode} (authentication-bearing output withheld)")
                raise
        self.command_result(process.returncode, stdout, stderr, start, binary)
        self.check_interruption()
        if check and process.returncode != 0:
            raise FixtureError(f"command failed ({process.returncode}): {argv[0]}")
        return subprocess.CompletedProcess(argv, process.returncode, stdout, stderr)

    def command_result(self, status, stdout, stderr, start, binary=False):
        if binary:
            self.log(f"stdout: {len(stdout)} bytes, SHA-256 {hashlib.sha256(stdout).hexdigest()}")
            stdout = ""
            stderr = stderr.decode(errors="replace")
        for output in (stdout, stderr):
            if output:
                self.log(output)
        self.log(f"exit {status} ({time.monotonic() - start:.1f}s)")

    def git(self, *args, cwd=None, **kwargs):
        return self.run("git", *args, cwd=cwd, umask=0o077, **kwargs)

    def git_config(self, key, value):
        self.git("config", "--global", key, value)

    def podman(self, *args, **kwargs):
        return self.run("podman", *args, **kwargs)

    def exists(self, kind, name):
        result = self.podman(kind, "exists", name, check=False, timeout=20)
        if result.returncode not in (0, 1):
            raise FixtureError(f"could not inspect {kind} {name}")
        return result.returncode == 0

    def reserve(self, kind, name, resources):
        if self.exists(kind, name):
            raise FixtureError(f"refusing to reuse pre-existing {kind} {name}")
        self.record(kind, name)
        resources.append((kind, name))

    def prepare(self):
        self.run(
            "bash",
            ROOT / "tests/integration/wrapper-images.sh",
            "--prepare-only",
            "debian",
            "fedora",
            cwd=ROOT,
            timeout=3600,
        )
        # versions.env is the canonical, data-only pin file.
        match = re.search(
            r'^BASE_IMAGE_DEBIAN="([^"\n]+)"\s*(?:#.*)?$',
            (ROOT / "versions.env").read_text(),
            re.MULTILINE,
        )
        if not match:
            raise FixtureError("missing Debian image pin")
        for transport, image in IMAGES.items():
            self.podman(
                "build",
                "--build-arg",
                f"BASE_IMAGE_DEBIAN={match[1]}",
                "-t",
                image,
                "-f",
                FIXTURES / f"{transport}.Containerfile",
                FIXTURES,
                timeout=1800,
            )

    def start_agent(self):
        sock = self.env["SSH_AUTH_SOCK"]
        self.record("agent-socket", sock)
        self.log(f"$ ssh-agent -D -a {sock}")
        # Foreground agent is our own child; no parsing/evaluation of its
        # shell output and no reliance on a PID inherited from the caller.
        agent_log = write_file(self.root / "agent.log", "")
        with agent_log.open("a") as output:
            self.agent = subprocess.Popen(
                ["ssh-agent", "-D", "-a", sock],
                env=self.env,
                stdin=subprocess.DEVNULL,
                stdout=output,
                stderr=output,
                start_new_session=True,
                umask=0o077,
            )
        # Record the PID and Linux process start time together for manual
        # recovery; a reused PID alone never establishes ownership.
        try:
            start_time = (
                Path(f"/proc/{self.agent.pid}/stat").read_text().rsplit(") ", 1)[1].split()[19]
            )
            boot = Path("/proc/sys/kernel/random/boot_id").read_text().strip()
            self.record("agent-process", f"{self.agent.pid} {start_time} {boot}")
        except (OSError, IndexError):
            self.record("agent-process-unverified", self.agent.pid)
        deadline = time.monotonic() + 10
        while not Path(sock).is_socket():
            self.check_interruption()
            if self.agent.poll() is not None or time.monotonic() >= deadline:
                self.log(agent_log.read_text())
                raise FixtureError("test SSH agent did not start")
            time.sleep(0.05)

    def load_ssh_key(self):
        # Reissue a new disposable key when restoring after ssh-add -D. The
        # private file never persists while the agent is serving transfers.
        private = self.root / "client-key"
        public = private.with_suffix(".pub")
        public.unlink(missing_ok=True)
        try:
            self.run(
                "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "relay-fixture", "-f", private
            )
            private.chmod(0o600)
            self.remember_private_key(private)
            public.chmod(0o600)
            self.run("ssh-add", private)
            write_file(self.ssh_dir / "authorized_keys", public.read_text(), 0o644)
        finally:
            private.unlink(missing_ok=True)

    def start_server(self, transport, config, port, ca=None):
        name = self.server_name(transport)
        network = name + "-net"
        self.reserve("network", network, self.resources)
        self.podman("network", "create", "--opt", "isolate=true", network)
        self.reserve("container", name, self.resources)
        self.server_names.append(name)
        self.podman(
            "run",
            "--detach",
            "--name",
            name,
            "--network",
            network,
            "--publish",
            f"127.0.0.1::{port}",
            "--volume",
            f"{config}:/fixture:ro,Z",
            "--pull=never",
            IMAGES[transport],
        )
        address = self.podman("port", name, f"{port}/tcp").stdout.strip()
        match = re.fullmatch(r"127\.0\.0\.1:([0-9]+)", address)
        if not match or not 0 < int(match[1]) < 65536:
            raise FixtureError(f"{transport} server is not published on exactly one loopback port")
        host_port = int(match[1])
        context = ssl.create_default_context(cafile=str(ca)) if ca else None
        deadline = time.monotonic() + 15
        last_error = "no SSH banner"
        while True:
            self.check_interruption()
            try:
                with socket.create_connection(("127.0.0.1", host_port), timeout=0.5) as connection:
                    if context:
                        with context.wrap_socket(connection, server_hostname="127.0.0.1"):
                            break
                    if connection.recv(64).startswith(b"SSH-2.0-"):
                        break
            except OSError as error:
                last_error = str(error)
            if time.monotonic() >= deadline:
                raise FixtureError(
                    f"{transport} server did not become ready on its published port: {last_error}"
                )
            time.sleep(0.1)
        return host_port

    def setup_ssh(self):
        directory(self.ssh_dir, 0o755)
        host_key = self.ssh_dir / "host-key"
        self.run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "relay-host", "-f", host_key)
        host_key.chmod(0o600)
        self.remember_private_key(host_key)
        self.start_agent()
        self.load_ssh_key()
        port = self.start_server("ssh", self.ssh_dir, 2222)
        known_hosts = self.root / "home/.ssh/known_hosts"
        write_file(known_hosts, f"[127.0.0.1]:{port} " + host_key.with_suffix(".pub").read_text())
        config = write_file(
            self.root / "home/.ssh/config",
            f"""Host *
    BatchMode yes
    ConnectTimeout 5
    StrictHostKeyChecking yes
    UserKnownHostsFile {known_hosts}
    GlobalKnownHostsFile /dev/null
    IdentitiesOnly yes
    IdentityFile {self.root / "client-key.pub"}
    IdentityAgent {self.env["SSH_AUTH_SOCK"]}
    PreferredAuthentications publickey
    PasswordAuthentication no
    KbdInteractiveAuthentication no
    UpdateHostKeys no
    ForwardAgent no
""",
        )
        self.git_config("core.sshCommand", shlex.join(["ssh", "-F", str(config)]))
        self.ssh_url = f"ssh://git@127.0.0.1:{port}/srv/git/upstream.git"

    def setup_https(self):
        directory(self.tls_dir, 0o755)
        ca = self.root / "ca.crt"
        ca_key = self.root / "ca.key"
        key = self.tls_dir / "server.key"
        csr = self.root / "server.csr"
        cert = self.tls_dir / "server.crt"
        extension = write_file(
            self.root / "server.ext",
            "subjectAltName=IP:127.0.0.1\n"
            "basicConstraints=critical,CA:FALSE\n"
            "keyUsage=critical,digitalSignature,keyEncipherment\n"
            "extendedKeyUsage=serverAuth\nsubjectKeyIdentifier=hash\n"
            "authorityKeyIdentifier=keyid,issuer\n",
        )
        try:
            self.run(
                "openssl",
                "req",
                "-x509",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-days",
                "2",
                "-subj",
                "/CN=Jailbox relay test CA",
                "-addext",
                "basicConstraints=critical,CA:TRUE",
                "-addext",
                "keyUsage=critical,keyCertSign,cRLSign",
                "-addext",
                "subjectKeyIdentifier=hash",
                "-keyout",
                ca_key,
                "-out",
                ca,
            )
            self.remember_private_key(ca_key)
            self.run(
                "openssl",
                "req",
                "-newkey",
                "rsa:2048",
                "-nodes",
                "-subj",
                "/CN=127.0.0.1",
                "-keyout",
                key,
                "-out",
                csr,
            )
            self.run(
                "openssl",
                "x509",
                "-req",
                "-days",
                "2",
                "-in",
                csr,
                "-CA",
                ca,
                "-CAkey",
                ca_key,
                "-CAcreateserial",
                "-extfile",
                extension,
                "-out",
                cert,
            )
        finally:
            ca_key.unlink(missing_ok=True)
        key.chmod(0o600)
        self.remember_private_key(key)
        cert.chmod(0o644)
        ca.chmod(0o600)
        self.run(
            "openssl", "verify", "-x509_strict", "-verify_ip", "127.0.0.1", "-CAfile", ca, cert
        )
        # Apache's htpasswd SHA format is sufficient for this short-lived,
        # randomly generated fixture credential; no plaintext enters the server.
        digest = base64.b64encode(hashlib.sha1(self.password.encode()).digest()).decode()
        write_file(self.tls_dir / "htpasswd", f"fixture:{{SHA}}{digest}\n", 0o644)
        port = self.start_server("https", self.tls_dir, 443, ca=ca)
        self.https_url = f"https://127.0.0.1:{port}/git/upstream.git"
        self.credential = f"https://fixture:{self.password}@127.0.0.1:{port}\n"
        self.restore_https_credential()
        self.git_config("http.sslCAInfo", ca)
        self.git_config("credential.helper", shlex.join(["store", "--file", str(self.store)]))

    def restore_https_credential(self):
        write_file(self.store, self.credential)

    def install(self):
        self.run("bash", ROOT / "src/install.sh", cwd=ROOT, timeout=300, audit=self.audit_auth)
        version = self.run(
            self.root / "bin/jailbox", "--version", audit=self.audit_auth
        ).stdout.strip()
        if version != "jailbox dev" or not (self.root / "bin/git-remote-jailbox").is_symlink():
            raise FixtureError("checkout installation did not install the dev programs")

    def allocate_project(self, name):
        # The product derives its SSH port from the project path. Reuse the
        # headless fixture allocator so a later case cannot borrow a port
        # needed by another fixture or an unrelated listener.
        result = self.run(
            "bash",
            "-c",
            'source "$1" && source "$2" && test_fixture_project "$3" "$4" test_fixture_port_available',
            "relay-port",
            ROOT / "src/host/core/project/hash.sh",
            ROOT / "tests/lib/fixture-ports.sh",
            self.root / name,
            self.root / "port-claims",
        )
        project = Path(result.stdout.strip())
        if project.parent != self.root or not project.is_dir():
            raise FixtureError("fixture port allocator did not return an owned project")
        project.chmod(0o700)
        return project

    def new_project(self, name):
        project = self.allocate_project(name)
        self.git("init", "--initial-branch=main", cwd=project)
        return project

    def new_server_repository(self, name, transport="ssh"):
        if transport not in IMAGES or not re.fullmatch(r"[a-z0-9-]+", name):
            raise FixtureError("invalid fixture repository name or transport")
        endpoint = self.ssh_url if transport == "ssh" else self.https_url
        if not endpoint:
            raise FixtureError(f"{transport} fixture server has not started")
        repo = ServerRepository(
            transport, f"/srv/git/{name}.git", endpoint.rsplit("/", 1)[0] + f"/{name}.git"
        )
        user = "git" if transport == "ssh" else "www-data"
        self.podman(
            "exec",
            "--user",
            user,
            "--env",
            "GIT_CONFIG_GLOBAL=/dev/null",
            "--env",
            "GIT_CONFIG_NOSYSTEM=1",
            self.server_name(transport),
            "sh",
            "-c",
            'umask 077; test ! -e "$1" && git init --bare --initial-branch=main "$1"',
            "fixture",
            repo.path,
        )
        if transport == "https":
            self.server_git(repo, "config", "http.receivepack", "true")
        # All fixture repositories use the server's switchable refusal hook.
        self.server_git(repo, "config", "core.hooksPath", "/srv/git/upstream.git/hooks")
        return repo

    def server_name(self, transport):
        return f"jailbox-relay-{self.token}-{transport}"

    def server_git(self, repo, *args, **kwargs):
        user = "git" if repo.transport == "ssh" else "www-data"
        return self.podman(
            "exec",
            "--user",
            user,
            "--env",
            "GIT_CONFIG_GLOBAL=/dev/null",
            "--env",
            "GIT_CONFIG_NOSYSTEM=1",
            self.server_name(repo.transport),
            "git",
            "--git-dir",
            repo.path,
            *args,
            **kwargs,
        )

    def project_config(self, **overrides):
        # The project-config cases use HTTPS-only remotes. If one later uses
        # SSH, verify the fixture's core.sshCommand is replayed: OpenSSH's
        # default home comes from the passwd database, not the disposable HOME.
        values = {
            "DEV_IMAGE": DEV_IMAGE,
            "GIT_RELAY": "direct",
            "EPHEMERAL_HOME": "true",
            "PROTECTION_ANCHORS": "",
        }
        values.update(overrides)
        return dict(self.env, **{f"JAILBOX_CONFIG_{key}": value for key, value in values.items()})

    def register_project(self, project):
        # Reuse the repository's exact project-resource naming contract, not
        # a second copy of the hash/slug/suffix rules in Python. Validate every
        # name before recording ownership or attempting the first public up.
        planned = self.root / "planned-resources"
        write_file(planned, "")
        self.run(
            "bash",
            "-c",
            'source "$1" || exit 1; LEDGER_FILE=$2; ledger_record_project_resources "$3"',
            "relay-ledger",
            ROOT / "tests/lib/resource-ledger.sh",
            planned,
            project,
        )
        resources = [tuple(line.split()) for line in planned.read_text().splitlines()]
        if (
            not resources
            or any(len(entry) != 2 for entry in resources)
            or resources[0][0] != "container"
        ):
            raise FixtureError("could not determine project resource names")
        for kind, name in resources:
            if self.exists(kind, name):
                raise FixtureError(f"refusing to reuse pre-existing {kind} {name}")
        self.record("project", project)
        for kind, name in resources:
            self.record(kind, name)
        self.projects.append((project, resources))
        return resources[0][1]

    def jailbox(self, project, *args, env=None, **kwargs):
        # Inspect product logs before stop/clean can remove them. A detected
        # leak must fail the test, but never prevent the cleanup owner running.
        if self.audit_auth and not self.cleaning and args[0] in ("stop", "--clean"):
            self.check_product_logs()
        result = self.run(
            self.root / "bin/jailbox",
            *args,
            cwd=project,
            env=env or self.project_config(),
            audit=self.audit_auth,
            **kwargs,
        )
        return result

    def case(self, name, function):
        self.log(f"CASE {name}")
        started = time.monotonic()
        try:
            result = function()
        except Exception:
            self.log(f"FAIL {name} ({time.monotonic() - started:.1f}s)")
            raise
        self.log(f"PASS {name} ({time.monotonic() - started:.1f}s)")
        return result

    def cleanup(self, failed):
        self.cleaning = True
        errors = []

        def attempt(label, action):
            try:
                action()
            except Exception as error:
                errors.append(label)
                self.log(f"Cleanup/diagnostic failure ({label}): {error}")

        def server_logs(name):
            try:
                self.podman("logs", name, check=False, timeout=20)
            except Exception as error:
                self.log(f"Could not collect server logs ({name}): {error}")

        if failed:
            for name in self.server_names:
                server_logs(name)
        # Public cleanup first, while the isolated installation, Git config,
        # relay credentials and server dependencies are still present.
        for project, resources in reversed(self.projects):
            attempt(
                f"project {project.name}",
                lambda project=project: self.jailbox(project, "--clean", timeout=120),
            )
            for kind, name in resources:

                def verify(kind=kind, name=name):
                    if self.exists(kind, name):
                        raise FixtureError(f"project resource remains: {kind} {name}")

                attempt(f"project resource {name}", verify)
        if errors and not failed:
            for name in self.server_names:
                server_logs(name)
        # Our fixture containers are removed before their networks. Do not
        # force-remove networks: an unexpected attachment is a cleanup failure.
        for kind, name in reversed(self.resources):

            def remove(kind=kind, name=name):
                if self.exists(kind, name):
                    if kind == "container":
                        try:
                            # Logs are already collected; skip the stop grace period.
                            self.podman("rm", "-f", "--time", "0", name)
                        except Exception:
                            server_logs(name)
                            raise
                    else:
                        self.podman("network", "rm", name, timeout=30)
                if self.exists(kind, name):
                    raise FixtureError(f"fixture resource remains: {kind} {name}")

            attempt(f"{kind} {name}", remove)
        if self.agent is not None:

            def stop_agent():
                if self.agent.poll() is None:
                    self.agent.terminate()
                    try:
                        self.agent.wait(timeout=5)
                    except subprocess.TimeoutExpired:
                        self.agent.kill()
                        self.agent.wait(timeout=5)

            attempt("SSH agent", stop_agent)
        # Authentication material is never needed for exact-resource cleanup.
        # Remove the plaintext store even if a fixture directory must survive.
        if self.root_created:
            attempt("credential store", lambda: self.store.unlink(missing_ok=True))
        if self.root_created:
            if errors:
                self.log(f"Preserving fixture directory for exact-resource recovery: {self.root}")
            else:
                attempt("fixture directory", lambda: shutil.rmtree(self.root))
        if not errors:
            attempt("resource ledger", lambda: self.ledger.unlink(missing_ok=True))
        return not errors
