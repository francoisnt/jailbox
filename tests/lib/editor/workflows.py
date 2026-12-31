"""Exercise editor attachment, policy switches and publication through the public CLI."""

import json
from pathlib import Path
import shutil
import subprocess
import sys
from uuid import uuid4
from editor.proof import check_settings
from editor.session import Session, until
from workspace import CLI, CORE, LIB, FIXTURES
from resource_ledger import record
from project_identity import subnet_offset
from shell_connection import read_proxy

PROOF = ".jailbox-editor-proof"
ACTIVE = ".jailbox-editor-ext-activated"
RESULT = ".jailbox-editor-task-result"
SETTINGS = ".jailbox-editor-settings.json"
RUN = ".jailbox-editor-run-id"
EDITOR = LIB / "editor"
GITHUB = ["github.com", "release-assets.githubusercontent.com"]
MICROSOFT = [
    "update.code.visualstudio.com",
    "vscode.download.prss.microsoft.com",
    "main.vscode-cdn.net",
]


class Editor(Session):
    artifacts = (PROOF, ACTIVE, RESULT, SETTINGS)

    def __init__(self, stage, binary, timeout):
        super().__init__(stage, "editor")
        self.timeout = timeout
        self.binary = Path(binary)
        self.editor = self.binary.name
        self.clone = self.state / "git-relay/clone"
        self.tools = self.root / ".vscode/test-editor-bin"
        self.policy = self.root / "jailbox.conf"
        self.settings = self.profile / "User/settings.json"
        self.launch_logs = self.logs / f"{self.name}.host-editor"
        self.env.update(
            JAILBOX_TEST_EDITOR_REAL=str(self.binary),
            JAILBOX_TEST_CLI=str(CLI),
            JAILBOX_TEST_EDITOR_LOG_DIR=str(self.launch_logs),
            JAILBOX_TEST_SEED_SETTINGS="0",
        )
        self.subnet = 1 + subnet_offset(self.ctr)

    def occupy(self):
        name = self.ctr + "-editor-collision"
        target = f"10.240.{self.subnet}.0/24"
        record(self.stage.ledger, [("network", name)])
        network = ["podman", "network"]
        if not subprocess.run(
            [*network, "create", "--internal", "--subnet", target, name], capture_output=True
        ).returncode:
            return
        names = self.run(*network, "ls", "--format", "{{.Name}}")
        (self.logs / f"{self.ctr}.network-names").write_text(names)
        for other in names.splitlines():
            result = subprocess.run(
                [
                    *network,
                    "inspect",
                    other,
                    "--format",
                    "{{range .Subnets}}{{println .Subnet}}{{end}}",
                ],
                capture_output=True,
                text=True,
            )
            (self.logs / f"{self.ctr}.network-inspect-error").write_text(result.stderr)
            (self.logs / f"{self.ctr}.subnets").write_text(result.stdout)
            if result.returncode:
                if subprocess.run([*network, "exists", other]).returncode != 1:
                    raise RuntimeError(result.stderr)
            elif target in result.stdout.splitlines():
                return
        raise RuntimeError(f"could not occupy {target}")

    def machine(self):
        env = dict(
            self.env,
            JAILBOX_CONFIG_DEV_IMAGE=self.image,
            JAILBOX_CONFIG_PROTECTION_ANCHORS_0="jailbox.conf",
        )
        if self.name == "debian":
            env.update(
                JAILBOX_CONFIG_HOME_SETUP_SCRIPT="setup-home.sh",
                JAILBOX_CONFIG_EPHEMERAL_HOME="false",
            )
        elif self.name == "egress":
            hosts = GITHUB if self.editor == "codium" else MICROSOFT
            env.update(
                {
                    f"JAILBOX_CONFIG_EGRESS_ALLOW_{i}": host
                    for i, host in enumerate(["api.ipify.org", *hosts])
                }
            )
        return env

    def fresh(self, purpose, workspace=None):
        # The proof extension runs its HTTPS control only for the initial -egress task.
        self.run_id = f"{uuid4().hex}-{purpose}"
        workspace = workspace or self.clone
        (workspace / RUN).write_text(self.run_id + "\n")
        for name in self.artifacts:
            (workspace / name).unlink(missing_ok=True)

    def fixture(self):
        self.tools.mkdir(parents=True)
        self.fresh(self.name, self.root)
        self.env["PATH"] = f"{self.tools}:{self.env['PATH']}"
        (self.root / "README.txt").write_text(f"jailbox editor smoke fixture for {self.name}\n")
        script = self.root / ".vscode/jailbox-validate.sh"
        shutil.copy(LIB.parent / "e2e/editor-validate.sh", script)
        script.chmod(0o755)
        task = {
            "label": "jailbox: validate remote session",
            "type": "shell",
            "command": "bash .vscode/jailbox-validate.sh",
            "options": {"cwd": "${workspaceFolder}"},
            "group": {"kind": "build", "isDefault": True},
            "runOptions": {"runOn": "folderOpen"},
            "problemMatcher": [],
        }
        (script.parent / "tasks.json").write_text(
            json.dumps({"version": "2.0.0", "tasks": [task]}, indent=2)
        )
        wrapper = self.tools / self.editor
        shutil.copy(FIXTURES / "editor-smoke/editor.py", wrapper)
        wrapper.chmod(0o755)
        config = f"DEV_IMAGE={self.image}\nEDITOR={self.editor}\n"
        if self.name == "egress":
            config += "EGRESS_ALLOW=api.ipify.org\n"
        if self.name == "debian":
            config += "HOME_SETUP_SCRIPT=setup-home.sh\n"
            setup = self.root / "setup-home.sh"
            setup.write_text("#!/bin/sh\nexit 37\n")
            setup.chmod(0o755)
        self.policy.write_text(config)
        self.git_identity(
            self.logs / f"{self.name}.gitconfig", "Editor Fixture", "fixture@example.invalid"
        )
        self.run("git", "init", "--template=", "-q", "-b", "main")
        self.run(
            "git",
            "add",
            "README.txt",
            "jailbox.conf",
            ".vscode/tasks.json",
            ".vscode/jailbox-validate.sh",
            RUN,
        )
        if self.name == "debian":
            protected = self.root / "editor-protected.txt"
            protected.write_text("protected file\n")
            protected.chmod(0o644)
            self.run("git", "add", protected.name)
        self.run("git", "commit", "-qm", "editor fixture")

    def launch(self):
        env = dict(self.machine(), JAILBOX_TEST_SEED_SETTINGS="1")
        if self.name == "debian":
            attempt = self.logs / "debian.editor-attempt"
            env.update(
                JAILBOX_TEST_EDITOR_ATTEMPT_FILE=str(attempt), JAILBOX_TEST_REQUIRE_HOME_SETUP="1"
            )
            saved = self.logs / "debian.persistent.conf"
            shutil.copy(self.policy, saved)
            with self.policy.open("a") as f:
                print("EPHEMERAL_HOME=true", file=f)
            result = subprocess.run(
                [CLI],
                cwd=self.root,
                env=env,
                input=b"",
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
            )
            (self.logs / "debian.setup-failure").write_bytes(result.stdout)
            assert (
                result.returncode
                and not attempt.exists()
                and b"HOME_SETUP_SCRIPT failed (exit 37)" in result.stdout
            ), result
            shutil.copy(saved, self.policy)
            (self.root / "setup-home.sh").write_text("""#!/bin/sh
set -e
git config --global user.name "Sandbox Editor Fixture"
git config --global user.email editor-sandbox@example.invalid
touch "$HOME/.jailbox-test-home-setup"
""")
        print(self.run(CLI, env=env))

    def install(self):
        self.remote(
            "cat > /tmp/jailbox-editor-proof.vsix",
            input=(self.logs / "jailbox-editor-proof.vsix").read_bytes(),
        )
        print(self.remote("bash -s", input=(EDITOR / "install-proof-extension.sh").read_bytes()))

    def activate(self):
        baseline = until(self.connections, 10)
        self.run(
            sys.executable,
            FIXTURES / "editor-smoke/editor.py",
            "--user-data-dir",
            self.profile,
            "--new-window",
            "--remote",
            "ssh-remote+" + self.ctr,
            "/home/jailbox/project",
        )
        self.ready(baseline)
        until((self.clone / ACTIVE).is_file, self.timeout)

    def validate(self):
        result = self.clone / RESULT
        until(result.is_file, self.timeout + 60)
        records = result.read_text().splitlines()
        print(records)
        assert {f"run_id={self.run_id}", "task_exit_code=0"} <= set(records)
        if "task_source=workspace" not in records:
            print("Task supplied by editor API after discovery timed out")
        proof = self.clone / PROOF
        assert proof.is_file() and not proof.is_symlink()
        expected = {
            f"run_id={self.run_id}",
            "workspace_writable=yes",
            "pwd=/home/jailbox/project",
            "image_git=yes",
            "proxy_configured=" + ("yes" if self.name == "egress" else "no"),
        }
        missing = expected - set(proof.read_text().splitlines())
        assert not missing, missing
        self.stage.check(True, "fresh remote task succeeded with expected workspace, Git and proxy")

    def verify_settings(self):
        proxy = read_proxy(
            self.root, CORE, self.logs / f"{self.name}.editor-connection", self.machine()
        )
        for path in (self.settings, self.clone / SETTINGS):
            check_settings(path, self.config, self.root)
        if self.name == "egress":
            assert "allowed_https=yes" in (self.clone / RESULT).read_text().splitlines()
            assert proxy and proxy != f"http://10.240.{self.subnet}.2:8888"

    def reopen(self, mode, *args):
        self.close()
        baseline = until(self.connections, 10)
        if mode == "resume":
            self.run("podman", "stop", self.ctr)
        self.fresh(mode)
        self.run(CLI, *args)
        self.ready(baseline)
        self.validate()
        self.stage.check(True, f"public {mode} opens a working editor")

    def configure(self, editor, hosts="api.ipify.org", anchors=""):
        self.policy.write_text(
            f"DEV_IMAGE={self.image}\nEDITOR={editor}\nEGRESS_ALLOW={hosts}\nPROTECTION_ANCHORS={anchors}\n"
        )

    def workflows(self):
        comment = "// developer comment"
        with self.settings.open("a") as stream:
            print("\n" + comment, file=stream)
        self.reopen("reopen")
        self.reopen("resume")
        assert comment in self.settings.read_text().splitlines()
        check_settings(self.clone / SETTINGS, self.config, self.root)
        if self.name != "egress":
            return
        self.close()
        other = "code" if self.editor == "codium" else "codium"
        shutil.copy(FIXTURES / "editor-client/editor.py", self.tools / other)
        (self.tools / other).chmod(0o755)
        trace = self.root / "switch-trace"
        trace.touch()
        self.env["FAKE_TRACE"] = str(trace)
        selected = self.root / "selected.conf"

        def refuse(*args):
            result = subprocess.run(
                [CLI, *args],
                env=self.env,
                cwd=self.root,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
            )
            (self.root / "refusal").write_bytes(result.stdout)
            assert result.returncode and b"jailbox stop" in result.stdout, result

        refuse("--no-editor")
        self.configure(other)
        refuse()
        assert "launch:" not in trace.read_text()
        self.configure(self.editor)
        shutil.copy(self.policy, selected)
        refuse("--config", selected.name)
        self.run(CLI, "stop")
        hosts = ",".join(["api.ipify.org", *reversed(GITHUB + MICROSOFT), "api.ipify.org"])
        anchors = "jailbox.conf,selected.conf"
        self.configure(self.editor, hosts, anchors)
        shutil.copy(self.policy, selected)
        self.run(CLI, "--no-editor")
        self.configure(other, hosts, anchors)
        trace.write_bytes(b"")
        self.run(CLI)
        assert f"launch:{other}" in trace.read_text().splitlines()
        self.reopen("switch", "--config", selected.name)
        assert comment in self.settings.read_text().splitlines()

    def relay(self):
        self.close()
        self.run(CLI, "stop")
        log = self.logs / "debian.git-relay"
        log.mkdir()
        self.env["PATH"] = f"{CLI.parent}:{self.env['PATH']}"
        with self.policy.open("a") as stream:
            print("GIT_RELAY=direct\nREADONLY_PATHS=editor-protected.txt", file=stream)
        mode = ".jailbox-editor-git-mode"
        (self.clone / mode).write_text("direct\n")

        def git(*args):
            return self.run("git", *args)

        original = git("rev-parse", "HEAD")
        for remote in ("origin", "fork"):
            server = log / f"{remote}.git"
            git("init", "-q", "--bare", "-b", "main", server)
            git("remote", "add", remote, server)
            git("push", "-q", remote, "main")
        hook = log / "fork.git/hooks/pre-receive"
        hook.parent.mkdir(exist_ok=True)
        hook.write_text("#!/bin/sh\nexit 1\n")
        hook.chmod(0o755)
        result = self.clone / ".jailbox-editor-git-result"

        def launch(policy):
            self.run(CLI, input=b"yes\n" if policy == "direct" else b"")
            self.ready()
            until(result.is_file, self.timeout + 60)
            shutil.copy(result, log / policy)
            lines = result.read_text().splitlines()
            print(lines)
            assert {f"run_id={self.run_id}", f"mode={policy}", "status=ok"} <= set(lines)

        launch("direct")
        assert git("rev-parse", "HEAD") == original and not (self.root / "editor-work.txt").exists()
        origin = f"--git-dir={log}/origin.git"
        git("fetch", "-q", "jailbox")
        tip = git(origin, "rev-parse", "refs/heads/editor-work")
        assert (
            git(origin, "show", "-s", "--format=%ae %ce", tip)
            == "editor-sandbox@example.invalid editor-sandbox@example.invalid"
        )
        assert git("rev-parse", "refs/remotes/jailbox/editor-work") == tip
        self.close()
        self.run(CLI, "stop")
        git("fetch", "-q", "jailbox")
        assert git("rev-parse", "refs/remotes/jailbox/editor-work") == tip
        (self.clone / mode).write_text("hold\n")
        result.unlink()
        self.policy.write_text(
            self.policy.read_text().replace("GIT_RELAY=direct", "GIT_RELAY=hold")
        )
        launch("hold")
        absent = subprocess.run(
            ["git", origin, "rev-parse", "-q", "--verify", "refs/heads/editor-held"],
            env=self.env,
            cwd=self.root,
        )
        assert absent.returncode == 1
        self.close()
        self.run(CORE, "--clean")
        self.stage.check(True, "direct publication, fetch after stop and hold refusal")
