from pathlib import Path
import sys
import unittest
import os
import re
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine
from cli_fixture import ROOT

RESET = "Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone"
HOME_MISMATCH = f"First check.*EPHEMERAL_HOME=false.*{RESET}.*ephemeral mode.*original launch"
DIGEST = "configuration and jailbox version"
STOP = "jailbox stop"
UP = "jailcore up"


class Attachment(Machine):
    def setUp(self):
        super().setUp()
        self.ssh = self.root / "ssh-calls"
        self.env.update(CONVERGENCE_SSH_LOG=str(self.ssh))
        self.state.mkdir()
        self.proxy = ""

    def snapshot(self):
        return super().snapshot() | {
            path: path.read_bytes()
            for path in self.project.rglob("*")
            if not path.is_symlink() and path.is_file()
        }

    def terminal(self, env, expect="allow"):
        self.command(
            sys.executable,
            ROOT / "tests/lib/shell-terminal.py",
            "--cwd",
            self.project,
            "--output",
            self.root / "shell",
            "--expect",
            expect,
            "--",
            self.core,
            "shell",
            env=env,
        )
        return (self.root / "shell.stderr").read_text()

    def observe(self, diagnostic=None, *, public=False, cli=None, **env):
        before = self.snapshot()
        self.log.write_bytes(b"")
        self.ssh.write_bytes(b"")

        def unchanged():
            self.assertEqual(before, self.snapshot())
            self.assertFalse(self.log.read_bytes())

        status = None if diagnostic else 0
        result = self.command(cli or self.core, "connection-info", env=env, status=status)
        unchanged()
        if diagnostic:
            self.assertFalse(result.stdout)
            self.assertRegex(result.stderr.decode(), diagnostic)
        else:
            fields = dict(
                ssh_config=self.generation / "ssh_config",
                ssh_host=self.name,
                remote_path="/home/jailbox/project",
                project_id=self.name[-12:],
                proxy_url=self.proxy,
                git_relay="off",
                ephemeral_home=self.env.get("JAILBOX_CONFIG_EPHEMERAL_HOME", "false"),
            )
            self.assertEqual(
                result.stdout, os.fsencode("".join(f"{k}\t{v}\0" for k, v in fields.items()))
            )
        if public:
            data = b"attachment\0input\xff\n"
            env["CONVERGENCE_DRAIN_STDIN"] = "true"
            execution = self.launch("exec", "--", "cat", env=env, data=data, status=status)
            unchanged()
            self.assertEqual(execution.stdout, b"" if diagnostic else data)
            if diagnostic:
                self.assertRegex(execution.stderr.decode(), diagnostic)
            error = self.terminal(env, "refuse" if diagnostic else "allow")
            unchanged()
            if diagnostic:
                self.assertRegex(error, diagnostic)
        return result

    def foreign(self, suffix):
        network = self.name + suffix
        result = self.observe(
            "disconnect that container from this network before retrying",
            CONVERGENCE_FOREIGN_NETWORK=network,
        )
        self.assertIn(
            f"network '{network}' has unexpected container 'foreign-container'",
            result.stderr.decode(),
        )
        self.assertNotRegex(result.stderr, rb"jailbox (stop|--clean)")
        self.assertFalse(self.ssh.read_bytes())

    def test_absent_machine(self):
        self.observe(UP, public=True)

    def test_selected_config_protections(self):
        (self.project / "private").mkdir()
        (self.project / "jailbox.conf").touch()
        (self.project / "custom.conf").write_text(
            "DEV_IMAGE=localhost/convergence\nHIDDEN_PATHS=private\n"
        )
        for _ in range(2):
            self.command(ROOT / "src/libexec/jailbox", "--config", "custom.conf", "--no-editor")
            argv = (self.engine / f"container.{self.name}.argv").read_bytes().split(b"\0")
            self.assertIn(b"mask=/home/jailbox/project/private", argv)
            self.observe(
                "First check.*launch policy.*jailbox exec.*jailbox shell.*environment.*protections.*editor hosts.*jailbox stop.*original launch.*--config.*matching machine environment",
                public=True,
            )
            self.launch("stop")

    def test_installed_core(self):
        self.launch("up")
        self.observe(public=True)
        installed = self.root / "installed"
        (installed / "libexec").mkdir(parents=True)
        shutil.copy(ROOT / "src/libexec/jailbox-core", installed / "libexec")
        (installed / "jailcore").symlink_to("libexec/jailbox-core")
        (installed / "container").symlink_to(ROOT / "src/container")
        self.observe(cli=installed / "jailcore")

    def test_foreign_network_member(self):
        self.launch("up")
        self.foreign("-net")

    def test_connection_info_refuses_file_selection(self):
        self.launch("up")
        (self.project / "jailbox.conf").touch()
        before = self.snapshot()
        self.log.write_bytes(b"")
        result = self.command(
            ROOT / "src/libexec/jailbox", "--config", "jailbox.conf", "connection-info", status=None
        )
        self.assertFalse(result.stdout or self.log.read_bytes())
        self.assertEqual(before, self.snapshot())
        self.assertIn(b"--config cannot be used with connection-info", result.stderr)

    def test_unsafe_container_properties(self):
        self.launch("up")
        for prop in (
            "UsernsMode",
            "ReadonlyRootfs",
            "EffectiveCaps",
            "SecurityOpt",
            "Privileged",
            "PortBindings",
            "Mounts",
            "legacy-identity",
            ".Config.Env",
            '.Destination "/run/jailbox"',
        ):
            with self.subTest(property=prop):
                self.observe(STOP, public=prop == "ReadonlyRootfs", CONVERGENCE_BAD_PROPERTY=prop)

    def test_session_failures(self):
        self.launch("up")
        for failure in (
            "identity",
            "authorized-keys",
            "sockets",
            "hardening",
            "proxy-env",
            "direct-route",
            "mount:0",
        ):
            with self.subTest(failure=failure):
                self.observe(
                    STOP, public=failure == "hardening", CONVERGENCE_SESSION_RESULT=failure
                )
        self.observe("SSH validation command failed", CONVERGENCE_SSH_FAILURE="true")
        self.observe(UP, CONVERGENCE_MANAGED_SETTINGS_FAILURE="true")

    def test_home_and_credential_checks(self):
        self.launch("up")
        self.observe(HOME_MISMATCH, JAILBOX_CONFIG_EPHEMERAL_HOME="true")
        self.observe("could not inspect", CONVERGENCE_INSPECT_ERROR="volume")
        key = self.generation / "key"
        key.chmod(0o644)
        self.observe("SSH generation")
        key.chmod(0o600)
        self.launch("stop")
        self.observe(UP)

    def test_resumed_container_and_stale_network(self):
        self.launch("up")
        (self.engine / f"container.{self.name}.status").write_text("exited\n")
        self.observe(UP)
        self.launch("up")
        self.observe()
        (self.engine / f"network.{self.name}-net-internal").write_text("0" * 64 + "\n")
        self.observe(DIGEST)
        self.launch("stop")

    def test_filtered_network(self):
        self.env.update(JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com")
        self.proxy = "http://10.240.57.2:8888"
        self.launch("up")
        self.observe(public=True)
        self.foreign("-net-internal")
        self.foreign("-net-external")
        self.observe(CONVERGENCE_UPSTREAM_FAILURE="true")
        self.assertNotRegex(self.ssh.read_text(), r"(?m)^readiness upstream ")
        self.observe("proxy", CONVERGENCE_PROXY_FAILURE="true")
        self.observe("transport failed", public=True, CONVERGENCE_DENIAL_TRANSPORT_FAILURE="true")
        self.observe("outside the allowlist", CONVERGENCE_DENIAL_CODE="200")
        self.observe(UP, CONVERGENCE_MANAGED_SETTINGS_FAILURE="true")
        (self.engine / f"container.{self.name}-proxy").unlink()
        self.observe(UP)
        self.launch("stop")

    def tools(self, name, tools):
        folder = self.root / name
        folder.mkdir(exist_ok=True)
        for tool in tools.split():
            source = shutil.which(tool, path=self.env["PATH"])
            if source:
                (folder / tool).symlink_to(source)
        return {"PATH": str(folder)}

    def test_removed_build_input(self):
        del self.env["JAILBOX_CONFIG_DEV_IMAGE"]
        self.env.update(JAILBOX_CONFIG_READONLY_PATHS="")
        file = self.project / "Containerfile"
        for explicit in (False, True):
            file.write_text("FROM debian\n")
            file.chmod(0o644)
            if explicit:
                self.env.update(JAILBOX_CONFIG_DEV_CONTAINERFILE=file.name)
            self.launch("up")
            file.unlink()
            result = self.observe(DIGEST, CONVERGENCE_SSH_FAILURE="true")
            self.assertFalse(self.ssh.read_bytes())
            self.assertNotRegex(
                result.stderr, b"no Containerfile found|configured Containerfile does not exist"
            )
            self.launch("stop")

    def use_image(self):
        self.env.update(JAILBOX_CONFIG_READONLY_PATHS="")
        file = self.project / "Containerfile"
        self.env.update(
            JAILBOX_CONFIG_DEV_IMAGE="localhost/convergence",
            JAILBOX_CONFIG_DEV_CONTAINERFILE="missing",
        )
        file.symlink_to("nowhere")
        self.launch("up")

    def test_attachment_prerequisites(self):
        self.use_image()
        self.observe()
        self.observe(
            "required command not found: ssh-keygen",
            **self.tools("no-keygen", "bash dirname basename podman ssh"),
        )
        for suffix in ("\t", "\n"):
            self.observe("ASCII control character", XDG_STATE_HOME=str(self.root / suffix))

    def test_home_recovery_precedes_credential_and_policy_errors(self):
        self.use_image()
        key = self.generation / "key"
        key.chmod(0o644)
        self.observe(
            HOME_MISMATCH, JAILBOX_CONFIG_MEMORY_LIMIT="3g", JAILBOX_CONFIG_EPHEMERAL_HOME="true"
        )
        volume = self.engine / f"volume.{self.name}-home"
        volume.write_text("corrupt\n")
        self.observe(RESET, JAILBOX_CONFIG_MEMORY_LIMIT="3g")
        volume.write_text("false\n")
        key.chmod(0o600)
        self.launch("--clean")

    def test_ephemeral_resume(self):
        self.env.update(JAILBOX_CONFIG_EPHEMERAL_HOME="true")
        self.use_image()
        self.observe(
            "First check.*jailbox stop.*deletes the recorded ephemeral home.*jailcore up.*matching machine environment",
            public=True,
            JAILBOX_CONFIG_MEMORY_LIMIT="3g",
        )
        (self.engine / f"container.{self.name}.status").write_text("exited\n")
        self.assertNotIn(b"jailbox stop", self.observe(UP).stderr)
        self.launch("up")
        self.observe()

    def test_project_permissions_and_receipt(self):
        self.env.update(JAILBOX_CONFIG_EPHEMERAL_HOME="true")
        self.launch("up")
        result = self.observe(
            "correct host project ownership and permissions",
            CONVERGENCE_SESSION_RESULT="project-write",
        )
        self.assertNotRegex(result.stderr, b"jailbox stop|jailbox --clean")
        receipt = self.generation / "container-id"
        original = receipt.read_bytes()
        receipt.write_bytes(b"incomplete")
        self.observe("invalid container identity")
        receipt.write_bytes(original)
        self.launch("stop")

    def filtered_home(self):
        self.env.update(JAILBOX_CONFIG_EPHEMERAL_HOME="true")
        self.env.update(JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com")
        self.proxy = "http://10.240.57.2:8888"
        self.launch("up")

    def test_incomplete_installation(self):
        self.filtered_home()
        cli = self.root / "missing-installation/jailcore"
        cli.parent.mkdir()
        shutil.copy(self.core, cli)
        result = self.observe("could not read or render.*repair the jailbox installation", cli=cli)
        self.assertFalse(self.ssh.read_bytes())
        self.assertNotRegex(result.stderr, b"jailbox (stop|reset|--clean)")

    def test_minimal_attachment_tools(self):
        self.filtered_home()
        full = self.observe()
        restricted = self.tools(
            "attach-only",
            "bash dirname basename podman ssh ssh-keygen cat tr cut sed id stat wc tail cmp awk sha256sum shasum",
        )
        self.assertEqual(full.stdout, self.observe(**restricted).stdout)
        self.terminal(restricted)
        self.tools("attach-only", "base64 mktemp rm")
        self.assertEqual(
            self.launch("exec", "bash", "-c", "printf %s attached", env=restricted).stdout,
            b"attached",
        )

    def test_lanes(self):
        self.env.update(
            JAILBOX_CONFIG_DEV_CONTAINERFILE="missing",
            JAILBOX_CONFIG_EPHEMERAL_HOME="true",
            JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com",
        )
        self.proxy = "http://10.240.57.2:8888"
        (self.project / "Containerfile").symlink_to("nowhere")
        protected = self.project / "writable-directory/protected"
        protected.mkdir(parents=True)
        protected.chmod(0o755)
        protected.parent.chmod(0o755)
        file = self.project / "writable-file"
        file.write_text("original")
        file.chmod(0o644)
        self.env.update(JAILBOX_CONFIG_READONLY_PATHS_0="writable-directory/protected")

        def reuse():
            self.launch("up")
            self.launch("up")
            self.observe(public=True)

        for lane in ("writable-directory", "writable-file"):
            self.env.update(JAILBOX_CONFIG_WRITABLE_PATHS_0=lane)
            reuse()
            self.observe(
                STOP,
                public=True,
                CONVERGENCE_BAD_PROPERTY=f'.Destination "/home/jailbox/project/{lane}"',
            )
            self.observe(STOP, public=True, CONVERGENCE_SESSION_RESULT="lane-mount")
            if lane == "writable-directory":
                link = protected / "link"
                link.symlink_to("../../writable-file")
                (protected / "broken").symlink_to("missing")
                (protected / "cycle").symlink_to("cycle")
                self.observe(public=True)
                link.unlink()
                link.symlink_to("../..")
                self.observe(public=True)
                self.launch("up")
            del self.env["JAILBOX_CONFIG_WRITABLE_PATHS_0"]
            self.observe(STOP, public=True)
            self.launch("stop")
        for suffix in ("generated", "generated/policy", "generated/policy/output"):
            (protected / suffix).mkdir()
            (protected / suffix).chmod(0o755)
        base = "writable-directory/protected/generated"
        self.env.update(
            JAILBOX_CONFIG_READONLY_PATHS_1=base + "/policy",
            JAILBOX_CONFIG_WRITABLE_PATHS_0=base,
            JAILBOX_CONFIG_WRITABLE_PATHS_1=base + "/policy/output",
            JAILBOX_CONFIG_WRITABLE_PATHS_2=base,
        )
        reuse()
        self.observe(
            STOP,
            public=True,
            CONVERGENCE_BAD_PROPERTY=f'.Destination "/home/jailbox/project/{base}/policy"',
        )
        del self.env["JAILBOX_CONFIG_WRITABLE_PATHS_2"]
        self.observe(STOP, public=True)
        for key in ("READONLY_PATHS_0", "READONLY_PATHS_1", "WRITABLE_PATHS_0", "WRITABLE_PATHS_1"):
            del self.env["JAILBOX_CONFIG_" + key]
        for hidden in ("writable-file", "writable-directory"):
            self.launch("stop")
            self.env.update(JAILBOX_CONFIG_HIDDEN_PATHS_0=hidden)
            reuse()
            for prop in ("CreateCommand", "{{range .Mounts}}{{if not"):
                self.observe(STOP, public=True, CONVERGENCE_BAD_PROPERTY=prop)
            self.observe(STOP, public=True, CONVERGENCE_SESSION_RESULT="hidden-mask")
            del self.env["JAILBOX_CONFIG_HIDDEN_PATHS_0"]
            self.observe(STOP, public=True)
        self.launch("stop")
        self.env.update(JAILBOX_CONFIG_HIDDEN_PATHS_0="writable-file")
        self.log.write_bytes(b"")
        result = self.launch("up", env={"CONVERGENCE_REJECT_MASK": "true"}, status=None)
        self.assertIn(b"jailbox stop", result.stderr)
        self.assertNotIn(b"Sandbox is ready", result.stdout)
        self.assertEqual(len(re.findall(r"(?m)^run .*--cidfile ", self.log.read_text())), 1)
        self.assertFalse(
            (self.engine / f"container.{self.name}").exists() or self.generation.exists()
        )
        self.assertTrue((self.engine / "home").is_dir())
        self.launch("up")
        self.observe(public=True)


if __name__ == "__main__":
    unittest.main()
