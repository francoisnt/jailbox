from pathlib import Path
import os
import subprocess
import sys
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
from attachment import POLICY
from unittest.mock import Mock, patch
import headless_workflow


class Headless(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.project = self.root / "project"
        self.project.mkdir()

    def test_temporary_files_require_room_before_writing(self):
        for used, blocks, reason in (
            (512 * 1024**2, 262144, "MEMORY_LIMIT"),
            (0, 131072, "/tmp free space"),
        ):
            with self.subTest(reason=reason):
                case = Mock(spec=headless_workflow.Headless)
                case.remote.return_value = f"{1024**3}\n{used}\ntmpfs {blocks} 4096"
                with self.assertRaisesRegex(RuntimeError, reason):
                    headless_workflow.Headless.temporary_files(case)
                case.remote.assert_called_once()

    def test_status(self):
        (self.root / "bin").mkdir()
        cli = self.root / "bin/jailbox"
        cli.write_text("#!/bin/sh\necho absent\n")
        cli.chmod(0o755)
        stubs = self.root / "stubs"
        stubs.mkdir()
        for stage in ("debian", "alpine"):
            logs = self.root / f"logs/{stage}.status"
            logs.mkdir(parents=True)
            with patch.object(headless_workflow, "CLI", cli):
                status = headless_workflow.Status(self.project, logs)
                status("absent")
                status("absent")
            for index in (1, 2):
                for stream in ("expected", "stdout", "stderr"):
                    self.assertTrue((logs / f"{index}-absent.{stream}").is_file())
        self.assertFalse(list(stubs.iterdir()))

    def test_editors(self):
        tools = self.root / "tools"
        tools.mkdir()
        headless_workflow.editors(tools)
        settings = self.root / "profile/User/settings.json"
        for name, extension in [
            ("codium", "jeanp413.open-remote-ssh"),
            ("code", "ms-vscode-remote.remote-ssh"),
        ]:
            settings.unlink(missing_ok=True)

            def call(*args, reject=False, success=True):
                result = subprocess.run(
                    [tools / name, *args],
                    env=dict(
                        os.environ,
                        JAILBOX_E2E_PROJECT=str(self.project),
                        JAILBOX_E2E_REJECT_EDITOR=str(int(reject)),
                    ),
                    capture_output=True,
                    text=True,
                )
                self.assertEqual(result.returncode == 0, success, result)
                return result.stdout

            inventory = ["--extensions-dir", self.root / "extensions", "--list-extensions"]
            self.assertEqual(call(*inventory).strip(), extension)
            call(*inventory, reject=True, success=False)
            launch = [
                "--user-data-dir",
                self.root / "profile",
                "--remote",
                "ssh-remote+test",
                "/home/jailbox/project",
            ]
            call(*launch, success=False)
            settings.parent.mkdir(parents=True, exist_ok=True)
            settings.write_text('{"remote.SSH.configFile":"/test/ssh_config"}')
            call(*inventory[:2], *launch)
            call(*launch, reject=True, success=False)

    def test_policy(self):
        (self.project / "config").mkdir()
        for name in ("jailbox.conf", "config/runtime.conf"):
            path = self.project / name
            path.write_text(
                "GIT_RELAY=hold\nREADONLY_PATHS=protected-policy\nPROTECTION_ANCHORS=jailbox.conf,config/runtime.conf\n"
            )
            data = subprocess.check_output(
                [sys.executable, ROOT / "tests/lib/frontend_policy.py", self.project, path]
            )
            fields = [
                entry
                for entry in os.fsdecode(data).split("\0")
                if entry.startswith(
                    (
                        "JAILBOX_CONFIG_GIT_RELAY=",
                        "JAILBOX_CONFIG_READONLY_PATHS_",
                        "JAILBOX_CONFIG_PROTECTION_ANCHORS_",
                    )
                )
            ]
            self.assertCountEqual(fields, [f"{k}={v}" for k, v in POLICY.items()])

    def test_cancellation(self):
        subprocess.run(
            [sys.executable, ROOT / "tests/lib/check_forwarding_git_cancellation.py"], check=True
        )


if __name__ == "__main__":
    unittest.main()
