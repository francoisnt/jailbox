from pathlib import Path
import sys
import unittest
import json
import os
import shutil
import subprocess
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from editor.fixture import Fixture
from editor.workflows import ACTIVE, SETTINGS
from workspace import CLI, LIB


class Setup(Fixture):
    def test_launcher(self):
        trace = self.logs / "trace"

        def launch(*args, status=0, **env):
            trace.write_text("")
            result = subprocess.run(
                [self.case.tools / "codium", *args],
                env=self.case.env
                | {
                    "JAILBOX_TEST_CLI": str(self.logs / "cli"),
                    "JAILBOX_TEST_SEED_SETTINGS": "1",
                    "JAILBOX_TEST_EDITOR_LOG_DIR": "",
                }
                | env,
            )
            self.assertEqual(result.returncode, status)
            return trace.read_text().splitlines()

        settings = self.logs / "trace.settings"
        self.assertEqual(launch("--list-extensions"), ["codium --list-extensions"])
        self.assertFalse(settings.exists())
        self.assertEqual(
            launch("--folder-uri", "target"),
            ["cli exec -- bash -s", "codium --disable-workspace-trust --folder-uri target"],
        )
        for blocked in (False, True):
            home = self.logs / str(blocked)
            home.mkdir()
            if blocked:
                (home / ".vscodium-server").touch()
            result = subprocess.run(
                ["bash", "-s"], input=settings.read_bytes(), env=dict(os.environ, HOME=str(home))
            )
            self.assertEqual(bool(result.returncode), blocked)
            if not blocked:
                for server in (".vscode-server", ".vscodium-server"):
                    self.assertEqual(
                        json.loads((home / server / "data/Machine/settings.json").read_text()),
                        {
                            "security.workspace.trust.enabled": False,
                            "task.allowAutomaticTasks": "on",
                        },
                    )
        self.assertEqual(
            launch("--folder-uri", "target", SMOKE_EXEC_STATUS="23", status=23),
            ["cli exec -- bash -s"],
        )
        logs = self.logs / "editor logs"
        for code in (0, 24):
            lines = launch(
                "--folder-uri",
                "target with spaces",
                JAILBOX_TEST_SEED_SETTINGS="0",
                JAILBOX_TEST_EDITOR_LOG_DIR=str(logs),
                SMOKE_EDITOR_STATUS=str(code),
                status=code,
            )
            self.assertEqual(len(lines), 1)
            args = (self.logs / "trace.argv").read_text().split("\0")
            self.assertEqual(args[:3], ["--log", "trace", "--logsPath"])
            self.assertEqual(
                args[4:], ["--disable-workspace-trust", "--folder-uri", "target with spaces"]
            )
            log = (Path(args[3]) / "launcher.log").read_text().splitlines()
            self.assertIn("editor stdout", log)
            self.assertIn("editor stderr", log)
        self.assertEqual(len(list(logs.glob("*/launcher.log"))), 2)

    def test_policy(self):
        case = self.case
        self.assertIn("EGRESS_ALLOW=api.ipify.org", case.policy.read_text().splitlines())
        self.assertIn("EDITOR=codium", case.policy.read_text().splitlines())
        case.name = "debian"
        case.settings.parent.mkdir(parents=True)
        case.settings.write_text(
            json.dumps(
                {
                    "files.readonlyFromPermissions": True,
                    "remote.SSH.configFile": str(case.config),
                    "remote.SSH.enableAgentForwarding": False,
                    "remote.autoForwardPorts": False,
                }
            )
        )
        shutil.copy(case.settings, case.clone / SETTINGS)
        with patch("editor.workflows.read_proxy", return_value="") as proxy:
            case.verify_settings()
            env = proxy.call_args.args[-1]
            self.assertEqual(
                {k: v for k, v in env.items() if k.startswith("JAILBOX_CONFIG_")},
                dict(
                    JAILBOX_CONFIG_DEV_IMAGE=case.image,
                    JAILBOX_CONFIG_PROTECTION_ANCHORS_0="jailbox.conf",
                    JAILBOX_CONFIG_HOME_SETUP_SCRIPT="setup-home.sh",
                    JAILBOX_CONFIG_EPHEMERAL_HOME="false",
                ),
            )
        case.image = "different-stage-image"
        selected = case.root / "selected.conf"

        def policy(path):
            return [
                v
                for v in subprocess.check_output(
                    [sys.executable, LIB / "frontend_policy.py", case.root, path]
                ).split(b"\0")
                if v.startswith(b"JAILBOX_CONFIG_")
            ]

        for editor in ("codium", "code"):
            case.configure(editor, "example.com,editor.example", "jailbox.conf,selected.conf")
            if editor == "codium":
                shutil.copy(case.policy, selected)
                before = policy("jailbox.conf")
                self.assertIn(b"JAILBOX_CONFIG_DEV_IMAGE=different-stage-image", before)
            else:
                self.assertEqual(policy(case.policy), before)
                self.assertEqual(policy(selected), before)

    def test_activation(self):
        case = self.case
        case.profile = self.logs / "profile with spaces"
        (case.clone / ACTIVE).touch()
        with (
            patch.object(case, "connections", return_value={b"old"}),
            patch.object(case, "ready") as ready,
        ):
            case.activate()
            ready.assert_called_once_with({b"old"})
            args = (self.logs / "trace.argv").read_text().split("\0")
            self.assertEqual(
                args[-7:],
                [
                    "--disable-workspace-trust",
                    "--user-data-dir",
                    str(case.profile),
                    "--new-window",
                    "--remote",
                    "ssh-remote+" + case.ctr,
                    "/home/jailbox/project",
                ][-7:],
            )
            case.env["SMOKE_EDITOR_STATUS"] = "24"
            with self.assertRaises(subprocess.CalledProcessError):
                case.activate()
            self.assertEqual(ready.call_count, 1)

    def test_reopen(self):
        case = self.case
        marker = case.clone / ".jailbox-editor-run-id"
        self.assertTrue(marker.read_text().strip().endswith("-egress"))
        for mode in ("resume", "reopen", "launch-error", "close-error"):
            events = []

            def close():
                events.append("close")
                if mode == "close-error":
                    raise OSError()

            def launch(*args):
                if args == ("podman", "stop", case.ctr):
                    events.append("stop")
                    return
                self.assertEqual(args, (CLI,))
                self.assertFalse(marker.read_text().strip().endswith("-egress"))
                self.assertFalse(any((case.clone / name).exists() for name in case.artifacts))
                events.append("launch")
                if mode == "launch-error":
                    raise OSError()

            for name in case.artifacts:
                (case.clone / name).touch()
            with (
                patch.object(case, "close", close),
                patch.object(case, "connections", return_value={b"old"}),
                patch.object(case, "run", launch),
                patch.object(case, "ready", side_effect=lambda x: events.append(x)),
                patch.object(case, "validate", side_effect=lambda: events.append("validated")),
            ):
                if mode.endswith("error"):
                    with self.assertRaises(OSError):
                        case.reopen(mode)
                    self.assertEqual(
                        events, ["close"] if mode == "close-error" else ["close", "launch"]
                    )
                else:
                    case.reopen(mode)
                    self.assertEqual(
                        events,
                        ["close"]
                        + (["stop"] if mode == "resume" else [])
                        + ["launch", {b"old"}, "validated"],
                    )

    def test_network(self):
        case = self.case
        for status in (1, 0, 125):

            def run(args, **options):
                if args[2] == "inspect" and args[3] == "occupied":
                    return subprocess.CompletedProcess(args, 0, f"10.240.{case.subnet}.0/24\n", "")
                return subprocess.CompletedProcess(
                    args, status if args[2] == "exists" else 125, "", "inspect failed"
                )

            with (
                patch.object(case, "run", return_value="gone\noccupied"),
                patch("subprocess.run", run),
            ):
                if status == 1:
                    case.occupy()
                    for name in ("network-names", "subnets"):
                        self.assertTrue((self.logs / f"{case.ctr}.{name}").read_bytes())
                        self.assertFalse((case.clone / name).exists())
                else:
                    with self.assertRaisesRegex(RuntimeError, "inspect failed"):
                        case.occupy()


if __name__ == "__main__":
    unittest.main()
