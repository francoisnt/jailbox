from pathlib import Path
import sys
import unittest
import shutil
import re

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Machine
from cli_fixture import ROOT

IMAGE = "DEV_IMAGE=localhost/convergence\n"
EDITORS = {
    "code": [
        "update.code.visualstudio.com",
        "vscode.download.prss.microsoft.com",
        "main.vscode-cdn.net",
    ],
    "codium": ["github.com", "release-assets.githubusercontent.com"],
}


class Frontend(Machine):
    def setUp(self):
        super().setUp()
        self.frontend = ROOT / "bin/jailbox"
        self.config = self.project / "jailbox.conf"
        self.trace = self.root / "editor-trace"
        home = self.root / "home"
        home.mkdir()
        self.env.update(
            HOME=str(home),
            FAKE_TRACE=str(self.trace),
            JAILBOX_INOTIFY_MAX_USER_WATCHES_FILE=str(self.root / "no-limit"),
        )
        for name in EDITORS:
            editor = self.root / "bin" / name
            shutil.copy(ROOT / "tests/fixtures/editor-client/editor.py", editor)
            editor.chmod(0o755)
        self.log.touch()

    def file_cli(self, *args, **kwargs):
        return self.command(self.frontend, *args, **kwargs)

    def terminal(self, cli, expect):
        self.command(
            sys.executable,
            ROOT / "tests/lib/shell_terminal.py",
            "--cwd",
            self.project,
            "--output",
            self.root / "shell",
            "--expect",
            expect,
            "--",
            cli,
            "shell",
        )

    def test_local(self):
        self.config.write_text(IMAGE + "EDITOR=code\nEGRESS_ALLOW=example.com\n")
        tools = self.root / "local-bin"
        tools.mkdir()
        for tool in ("bash", "dirname", "readlink", "tr", "env"):
            (tools / tool).symlink_to(shutil.which(tool))
        selected = self.project / "selected.conf"
        selected.write_text("DEV_IMAGE=selected\nEDITOR=code\n")
        for config in (self.config, selected):
            self.file_cli("--config", config.name, "validate", env={"PATH": str(tools)})
        selected.write_text("DEV_IMAGE=selected\nREADONLY_PATHS=missing\n")
        self.file_cli("--config", selected.name, "validate", env={"PATH": str(tools)}, status=None)
        self.config.write_bytes(b"DEV_IMAGE=localhost/conver\0gence\n")
        for args in ([], ["--no-editor"], ["--config", "jailbox.conf", "validate"]):
            self.trace.write_bytes(b"")
            self.assertIn(b"NUL byte", self.file_cli(*args, status=None).stderr)
            self.assertFalse(self.log.read_bytes() or self.trace.read_bytes())

    def test_wildcard(self):
        self.config.write_text(IMAGE + "EGRESS_ALLOW=*.example.com\n")
        self.assertIn(b"limited to *.example.com\n", self.file_cli("--no-editor").stdout)
        self.config.write_text(IMAGE + "EGRESS_ALLOW=example.com\n")
        self.assertIn(b"jailbox stop", self.file_cli("--no-editor", status=None).stderr)

    def test_editors(self):
        for editor, bootstrap in EDITORS.items():
            with self.subTest(editor=editor):
                self.check_editor(editor, ["example.com", *bootstrap])

    def check_editor(self, editor, hosts):
        config = IMAGE + f"EDITOR={editor}\nEGRESS_ALLOW="
        self.config.write_text(config + "example.com\n")
        self.log.write_bytes(b"")
        self.file_cli(env={"FAKE_INVENTORY_STATUS": "42"}, status=None)
        self.assertFalse(self.log.read_bytes())
        self.trace.write_bytes(b"")
        result = self.file_cli(
            env=dict(
                JAILBOX_CONFIG_DEV_IMAGE="ignored-secret",
                JAILBOX_EDITOR="invalid",
                EDITOR="invalid",
            )
        )
        self.assertIn(b"JAILBOX_CONFIG_DEV_IMAGE", result.stderr)
        self.assertNotIn(b"ignored-secret", result.stderr)
        self.assertEqual(
            self.trace.read_text().splitlines(), [f"inventory:{editor}", f"launch:{editor}"]
        )

        def policy(names):
            return {
                "JAILBOX_CONFIG_PROTECTION_ANCHORS_0": "jailbox.conf",
                **{f"JAILBOX_CONFIG_EGRESS_ALLOW_{i}": name for i, name in enumerate(names)},
            }

        summary = "HTTP (80) and HTTPS (443) are limited to " + " ".join(hosts)
        self.assertIn(summary, result.stdout.decode().splitlines())
        self.assertIn(b"*. includes the name and all its subdomains", result.stdout)
        rules = self.generation.parent / "tinyproxy-filter"
        expected = "".join(
            f"^http://{re.escape(host)}(/|$)\n^{re.escape(host)}:443$\n" for host in sorted(hosts)
        )
        # Tinyproxy escapes dots only.
        expected = expected.replace(r"\-", "-")
        self.assertEqual(rules.read_text(), expected)
        self.assertIn(
            f"{self.config}:/home/jailbox/project/jailbox.conf:Z,ro", self.log.read_text()
        )
        self.launch("connection-info", env=policy(hosts))
        mode = self.state / "jailbox/launch-modes" / self.name[-12:]
        mode.unlink()
        self.assertIn(b"jailbox stop", self.file_cli("exec", "true", status=None).stderr)
        mode.write_text("headless\n")
        mode.chmod(0o600)
        self.assertIn(b"jailbox stop", self.file_cli("exec", "true", status=None).stderr)
        self.file_cli(env={"FAKE_EDITOR_STATUS": "44"}, status=44)
        self.assertEqual(mode.read_text().strip(), editor)
        self.assertEqual(self.file_cli("exec", "printf", "%s", "attached").stdout, b"attached")
        self.terminal(self.frontend, "allow")
        reordered = [*reversed(hosts), "example.com"]
        self.config.write_text(config + ",".join(reordered) + "\n")
        self.log.write_bytes(b"")
        self.launch("up", env=policy(reordered))
        for args in (["--no-editor"], []):
            reopened = self.file_cli(*args)
            self.assertIn("limited to " + " ".join(reordered[:-1]), reopened.stdout.decode())
        self.assertNotRegex(
            self.log.read_text(), r"(?m)^(run|start|stop|rm|network create|volume create)"
        )
        self.assertEqual(rules.read_text(), expected)
        before = self.snapshot()
        self.log.write_bytes(b"")
        changed = policy([*reversed(hosts), "changed.example.com"])
        for args in (["connection-info"], ["exec", "true"]):
            self.assertIn(b"jailbox stop", self.launch(*args, env=changed, status=None).stderr)
        self.command(
            sys.executable,
            ROOT / "tests/lib/shell_terminal.py",
            "--cwd",
            self.project,
            "--output",
            self.root / "shell",
            "--expect",
            "refuse",
            "--",
            self.core,
            "shell",
            env=changed,
        )
        self.assert_unchanged(before)
        self.config.write_text(IMAGE + "EDITOR=code\nEGRESS_ALLOW=changed.example.com\n")
        self.trace.write_bytes(b"")
        self.assertIn(b"--config", self.file_cli("exec", "true", status=None).stderr)
        self.terminal(self.frontend, "refuse")
        self.file_cli(status=None)
        self.assertEqual(self.trace.read_text().splitlines(), ["inventory:code"])
        self.assert_unchanged(before)
        if editor == "code":
            for state in ("running", "stopped", "networks", "home"):
                if state in ("stopped", "networks"):
                    args = ["stop"] if state == "stopped" else ["rm", "-f"]
                    for name in (self.name, self.name + "-proxy"):
                        self.command("podman", *args, name)
                if state == "home":
                    self.file_cli("stop")
                before = self.snapshot()
                self.log.write_bytes(b"")
                self.config.unlink()
                self.file_cli("init")
                self.assert_unchanged(before)
        self.launch("--clean")

    def test_anchors(self):
        selected = self.project / "selected.conf"
        external = self.root / "external.conf"
        for path in (selected, external, self.config):
            path.write_text(IMAGE)
        self.file_cli("--no-editor")
        before = self.snapshot()
        self.log.write_bytes(b"")
        self.assertIn(
            b"jailbox stop",
            self.file_cli("--config", selected.name, "--no-editor", status=None).stderr,
        )
        self.assert_unchanged(before)
        self.file_cli("--config", external, "--no-editor")
        self.assertNotRegex(
            self.log.read_text(), r"(?m)^(run|start|stop|rm|network create|volume create)"
        )
        self.file_cli("stop")
        self.log.write_bytes(b"")
        self.file_cli("--config", selected.name, "--no-editor")
        for anchor in (self.config, selected):
            self.assertIn(
                f"{anchor}:/home/jailbox/project/{anchor.name}:Z,ro", self.log.read_text()
            )
        self.env.update(JAILBOX_CONFIG_PROTECTION_ANCHORS_0=self.config.name)
        self.launch("connection-info", env={"JAILBOX_CONFIG_PROTECTION_ANCHORS_1": selected.name})
        before = self.snapshot()
        self.log.write_bytes(b"")
        self.launch("connection-info", status=None)
        self.assert_unchanged(before)
        config = IMAGE + "PROTECTION_ANCHORS=jailbox.conf,selected.conf"
        for path in (self.config, selected):
            path.write_text(config + "\n")
        self.file_cli("--no-editor")
        self.file_cli("--config", selected.name, "--no-editor")
        self.assertEqual(before, self.snapshot())
        # Reusing a running machine may synchronize downloader settings.
        self.assertLessEqual(set(self.log.read_text().splitlines()), {"sync"})
        self.log.write_bytes(b"")
        self.config.write_text(config + ",jailbox.conf\n")
        self.assertIn(b"jailbox stop", self.file_cli("--no-editor", status=None).stderr)
        self.assert_unchanged(before)
        self.file_cli("stop")
        self.file_cli("--no-editor")
        self.launch(
            "connection-info",
            env=dict(
                JAILBOX_CONFIG_PROTECTION_ANCHORS_1=selected.name,
                JAILBOX_CONFIG_PROTECTION_ANCHORS_2=self.config.name,
            ),
        )

    def test_permission_change(self):
        tool = self.root / "tool"
        tool.mkdir(parents=True)
        shutil.copy(self.frontend, tool)
        shutil.copy(ROOT / "tests/fixtures/change_workspace.py", tool / "jailcore")
        (tool / "jailcore").chmod(0o755)
        git = self.project / ".git"
        for mode in ("hold", "off"):
            self.launch("--clean")
            self.config.write_text(IMAGE + f"GIT_RELAY={mode}\n")
            for phase in ("create", "reuse", "resume"):
                if phase == "reuse":
                    self.file_cli("--no-editor")
                elif phase == "resume":
                    self.command("podman", "stop", self.name)
                if mode == "hold":
                    git.mkdir()
                self.log.write_bytes(b"")
                result = self.command(
                    tool / "jailbox",
                    "--no-editor",
                    env=dict(CHANGE_WORKSPACE=mode, REAL_CORE=str(self.core)),
                    status=None,
                )
                self.assertIn(b"host permission inputs changed", result.stdout + result.stderr)
                self.assertNotRegex(self.log.read_text(), r"(?m)^(run|start) ")
                if mode == "off":
                    git.rmdir()
        self.launch("--clean")
        git.mkdir()
        (self.project / "lane/private/open").mkdir(parents=True)
        self.config.write_text(IMAGE + "GIT_RELAY=off\nWRITABLE_PATHS=lane\n")
        self.file_cli("--no-editor", data=b"yes\n")
        self.file_cli("stop")
        self.config.write_text(
            IMAGE
            + "GIT_RELAY=off\nWRITABLE_PATHS=lane,lane/private/open\nREADONLY_PATHS=lane/private\n"
        )
        self.log.write_bytes(b"")
        self.file_cli("--no-editor")
        self.assertIn("/home/jailbox/project/lane/private:Z,ro", self.log.read_text())
        self.assertIn("/home/jailbox/project/lane/private/open:Z,rw", self.log.read_text())
        grant = self.state / "jailbox/permissions" / (self.name[-12:] + "-mount")
        original = grant.read_bytes()
        for action in ("reset", "--clean"):
            self.launch(action)
            self.assertEqual(grant.read_bytes(), original)


if __name__ == "__main__":
    unittest.main()
