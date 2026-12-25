"""One disposable project per worker. Reconstruct it before each command."""

import os
from pathlib import Path
import shutil
import sys

from project_identity import prefix, subnet_offset
from runner_log import ROOT, timestamp
from .processes import Commands, append, require

FILESYSTEM = Path(__file__).with_name("filesystem.py")
LANES = (
    "running",
    "stopped",
    "health-writable-mount",
    "health-undeclared-overlay",
    "health-missing-mask",
    "health-mask-overlay",
    "health-mask-socket",
)


def directory(path):
    path.mkdir(parents=True, exist_ok=True)
    path.chmod(0o755)


def data(path, text):
    path.write_text(text)
    path.chmod(0o644)


class Fixture(Commands):
    def __init__(self, fixture, log, ledger):
        super().__init__(fixture, log, ledger)
        self.unrelated = False
        self.selected = set()
        self.dev = prefix(self.project)
        self.proxy = self.dev + "-proxy"
        self.volume = self.dev + "-home"
        self.network = self.dev + "-net"
        self.internal = self.network + "-internal"
        self.external = self.network + "-external"
        self.extra = self.dev + "-fixture-extra"
        self.networks = (self.network, self.internal, self.external)
        self.images = (self.dev + "-dev", self.dev + "-image", self.proxy)
        self.hash = self.dev[-12:]
        self.state = fixture / "state/jailbox/projects" / self.hash
        self.generation = self.state / "ssh-generation"
        self.relay = self.state / "git-relay"
        self.clone = self.relay / "clone"
        self.origin = fixture / "relay-upstream.git"
        self.port = self.state / "ssh-port"

    def setup(self, core):
        directory(self.project)
        identity = self.fixture / "gitconfig"
        identity.write_text("[user]\n name = Jailbox Test\n email = jailbox-test@example.invalid\n")
        self.env.pop("GIT_CONFIG_PARAMETERS", None)
        real = self.fixture / "real"
        real.mkdir()
        self.env.update(
            GIT_CONFIG_GLOBAL=str(identity),
            GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_COUNT="0",
            XDG_STATE_HOME=str(self.fixture / "state"),
            LIFECYCLE_REAL_BIN=str(real),
        )
        for tool in ("podman", "ssh"):
            (real / tool).symlink_to(shutil.which(tool))
        runtime = self.cli.parent
        (runtime / "libexec").mkdir(parents=True)
        self.cli.symlink_to("libexec/jailbox-core")
        for name in (
            "host",
            "container",
            "libexec/images",
            "libexec/linux-amd64",
            "libexec/linux-arm64",
        ):
            (runtime / name).symlink_to(ROOT / "src" / name)
        shutil.copy2(core, runtime / "libexec/jailbox-core")
        self.git("init", "-q")
        append(self.project / ".git/info/exclude", "writable-lane/hidden/\nwritable-file")
        result = self.run(ROOT / "src/jailbox", "init", check=False, merge=True)
        (self.log / "init").write_bytes(
            b"".join(timestamp(line) + b"\n" for line in result.stdout.splitlines())
        )
        result.check_returncode()
        (self.project / "jailbox.conf").chmod(0o644)
        self.defaults()

    def configure(self, **values):
        self.env.update({"JAILBOX_CONFIG_" + k: v for k, v in values.items()})

    def defaults(self):
        self.env = {k: v for k, v in self.env.items() if not k.startswith("JAILBOX_CONFIG_")}
        self.configure(
            DEV_IMAGE="jailbox-test-debian",
            EGRESS_ALLOW="",
            EPHEMERAL_HOME="false",
            GIT_RELAY="off",
        )

    @property
    def egress(self):
        return bool(self.env.get("JAILBOX_CONFIG_EGRESS_ALLOW_0"))

    def reset(self):
        if (self.state / "forwarding").is_dir():
            self.run(ROOT / "src/jailcore", "stop")
        for kind, names in (
            ("container", (self.dev, self.proxy)),
            ("network", (*self.networks, self.extra)),
            ("volume", (self.volume,)),
        ):
            for name in names:
                if self.exists(kind, name):
                    if kind == "container":
                        self.podman("rm", "-f", name)
                    else:
                        self.podman(kind, "rm", name)
        self.podman("unshare", "rm", "-rf", "--", self.state)
        if self.origin.is_dir() and "jailbox" in self.git("remote").splitlines():
            self.git("remote", "remove", "jailbox")
        (self.fixture / "saved-key").unlink(missing_ok=True)
        self.defaults()

    def volume_path(self):
        path = self.podman("volume", "inspect", self.volume, "--format", "{{.Mountpoint}}")
        require(path.startswith("/") and path != "/", "missing home mountpoint")
        return Path(path)

    def seed(self):
        self.podman("unshare", sys.executable, FILESYSTEM, "seed", self.volume_path())

    def marker(self, retained):
        path = self.volume_path() / "lifecycle-marker"
        if retained == "keep":
            require(self.podman("unshare", "cat", path) == "retained", "home marker lost")
        else:
            require(
                self.run("podman", "unshare", "test", "-e", path, check=False).returncode == 1,
                "deleted home contents survived recovery",
            )

    def filesystem(self, *roots):
        return self.run("podman", "unshare", sys.executable, FILESYSTEM, "snapshot", *roots).stdout

    def hidden_lane(self):
        lane = self.project / "writable-lane"
        directory(lane)
        directory(lane / "hidden")
        data(lane / "hidden/data", "secret")
        self.configure(HIDDEN_PATHS_0="writable-lane/hidden")

    def nested_lane(self):
        for name in (
            "writable-lane",
            "writable-lane/protected",
            "writable-lane/protected/generated",
        ):
            directory(self.project / name)
        self.configure(
            WRITABLE_PATHS_0="writable-lane",
            READONLY_PATHS_0="writable-lane/protected",
            WRITABLE_PATHS_1="writable-lane/protected/generated",
        )

    def construct(self, key, mode, policy, requested):
        self.reset()
        if mode == "egress":
            del self.env["JAILBOX_CONFIG_EGRESS_ALLOW"]
            self.configure(
                EGRESS_ALLOW_0="jailbox-upstream.invalid"
                if key == "health-upstream"
                else "example.com"
            )
        if key == "health-protected-mount":
            data(self.project / "attachment-policy", "protected\n")
            self.configure(READONLY_PATHS_0="attachment-policy")
        if key in LANES:
            self.hidden_lane()
            data(self.project / "writable-file", "file lane\n")
            directory(self.project / "writable-lane/protected")
            if key == "stopped":
                self.configure(WRITABLE_PATHS_0="writable-file")
            else:
                self.nested_lane()
                directory(self.project / "writable-lane/protected/generated/policy")
                self.configure(
                    HIDDEN_PATHS_1="writable-file",
                    WRITABLE_PATHS_2="writable-lane/protected/generated",
                    READONLY_PATHS_1="writable-lane/protected/generated/policy",
                )
        if policy in ("true", "false"):
            self.configure(EPHEMERAL_HOME=policy)
        if key == "partial-ssh":
            partial = self.state / ".ssh-generation.interrupted"
            partial.mkdir(parents=True)
            self.state.chmod(0o700)
            partial.chmod(0o700)
            (partial / "key").write_text("partial")
        elif key.startswith("home-") or key == "corrupt-and-digest":
            value = {"empty": "", "corrupt": "garbage", "newline": "true\n"}.get(policy, policy)
            labels = [] if policy == "legacy" else ["--label", "jailbox.ephemeral-home=" + value]
            self.podman("volume", "create", *labels, self.volume)
            self.seed()
            if key == "corrupt-and-digest":
                self.podman(
                    "create",
                    "--name",
                    self.dev,
                    "--network",
                    "none",
                    "--label",
                    "jailbox.config-digest=invalid",
                    "-v",
                    self.volume + ":/home/jailbox",
                    "jailbox-test-debian",
                    "true",
                )
        elif key != "absent":
            if key == "collision-fallback":
                self.occupy()
            self.expect("up")
            self.seed()
            if key in ("running", "stopped", "networks-only", "mode-and-digest"):
                self.ssh(
                    self.dev,
                    "git config --global user.name Retained && git config --global user.email removed@example.invalid && git config --global --unset user.email",
                )
            self.damage(key)
        self.unrelated = self.state.is_dir()
        if self.unrelated:
            (self.state / "unrelated").write_text("unrelated runtime content\n")
            (self.state / "unrelated").chmod(0o600)
        self.configure(EPHEMERAL_HOME=requested)

    @property
    def first_subnet(self):
        return f"10.240.{1 + subnet_offset(self.dev)}.0/24"

    def occupy(self):
        if self.run(
            "podman",
            "network",
            "create",
            "--internal",
            "--subnet",
            self.first_subnet,
            self.extra,
            check=False,
        ).returncode:
            names = self.podman("network", "ls", "--format", "{{.Name}}").splitlines()
            require(
                any(
                    self.first_subnet
                    in self.podman(
                        "network",
                        "inspect",
                        name,
                        "--format",
                        "{{range .Subnets}}{{println .Subnet}}{{end}}",
                    ).splitlines()
                    for name in names
                ),
                "could not establish subnet collision",
            )

    def damage(self, key):
        dev, proxy = self.dev, self.proxy
        if key in ("stopped", "stopped-egress", "stopped-ephemeral") or key.startswith("ssh-"):
            self.podman("stop", dev)
        if key in ("mixed", "stopped-egress"):
            self.podman("stop", proxy)
        elif key in ("networks-only", "missing-dev"):
            self.podman("rm", "-f", dev, *([proxy] if key == "networks-only" else []))
            shutil.rmtree(self.generation)
        elif key in ("missing-proxy", "orphan-ssh"):
            self.podman("rm", "-f", proxy if key == "missing-proxy" else dev)
        elif key == "missing-network":
            self.podman("network", "disconnect", self.network, dev)
            self.podman("network", "rm", self.network)
        elif key in ("missing-internal", "missing-networks"):
            for name in (dev, proxy):
                self.podman("network", "disconnect", self.internal, name)
            self.podman("network", "rm", self.internal)
            if key == "missing-networks":
                self.podman("network", "disconnect", self.external, proxy)
                self.podman("network", "rm", self.external)
        elif key == "disconnected":
            self.podman("network", "disconnect", self.internal, dev)
        elif key == "unexpected-attachment":
            self.podman("network", "create", "--internal", self.extra)
            self.podman("network", "connect", self.extra, dev)
        elif key in ("missing-digest", "inconsistent-digest"):
            labels = (
                [] if key == "missing-digest" else ["--label", "jailbox.config-digest=" + "0" * 64]
            )
            self.podman("network", "create", *labels, self.network)
        elif key == "mismatched-digest":
            directory(self.project / "writable-lane")
            self.configure(WRITABLE_PATHS_0="writable-lane")
        elif key == "managed-blocks":
            self.podman(
                "exec",
                dev,
                "sh",
                "-c",
                'printf "# user curl preference\\n" > "$HOME/.curlrc"; printf "# user wget preference\\n" > "$HOME/.wgetrc"',
            )
        elif key.startswith("ssh-") or key == "mode-and-ssh":
            self.damage_ssh(key)

    def damage_ssh(self, key):
        g = self.generation
        private = g / "key"
        server = g / "server/ssh_host_ed25519_key.pub"
        if key in ("ssh-missing", "ssh-directory", "ssh-fifo"):
            private.unlink()
            if key == "ssh-directory":
                private.mkdir()
            if key == "ssh-fifo":
                os.mkfifo(private)
        elif key == "ssh-symlink":
            saved = self.fixture / "saved-key"
            private.rename(saved)
            private.symlink_to(saved)
        elif key == "ssh-owner":
            self.podman("unshare", "chown", "1", private)
        elif key in ("ssh-mode", "mode-and-ssh"):
            private.chmod(0o644)
        elif key == "ssh-parent-mode":
            (g / "server").chmod(0o777)
        elif key == "ssh-server-pair":
            shutil.copyfile(g / "key.pub", server)
        elif key == "ssh-client-pair":
            shutil.copyfile(server, g / "key.pub")
        elif key == "ssh-authorized":
            append(g / "server/authorized_keys", "altered")
        elif key == "ssh-pin":
            append(g / "known_hosts", "")
        elif key == "ssh-config":
            append(g / "ssh_config", "    StrictHostKeyChecking no")
        else:
            raise ValueError(key)
