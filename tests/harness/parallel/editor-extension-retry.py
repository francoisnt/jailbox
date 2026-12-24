"""Retry the identical pinned Marketplace request and check both editor installs."""

from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import call, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "ci"))
import host_setup as host


class Editors(unittest.TestCase):
    def test_retry(self):
        command = call(
            "code", "--install-extension", "ms-vscode-remote.remote-ssh@0.1.2", "--force"
        )
        for failures in (0, 2, 3):
            with (
                self.subTest(failures=failures),
                patch.object(
                    host,
                    "run",
                    side_effect=[subprocess.CalledProcessError(42, "code")] * failures + [None],
                ) as run,
                patch.object(host.time, "sleep") as sleep,
            ):
                if failures == 3:
                    with self.assertRaises(subprocess.CalledProcessError) as failure:
                        host.install_remote_ssh("0.1.2")
                    self.assertEqual(failure.exception.returncode, 42)
                else:
                    host.install_remote_ssh("0.1.2")
                self.assertEqual(run.call_args_list, [command] * min(failures + 1, 3))
                self.assertEqual(sleep.call_args_list, [call(5), call(10)] if failures else [])

    def test_pins(self):
        pins = dict(
            CODE_VERSION="1.2.3",
            CODIUM_VERSION="2.3.4",
            REMOTE_SSH_VERSION="3.4.5",
            OPEN_REMOTE_SSH_VERSION="4.5.6",
        )
        with (
            patch.object(host, "read_env", return_value=pins),
            patch.object(host, "run") as run,
            patch.object(
                host,
                "output",
                side_effect=[
                    "1.2.3\nsha",
                    "ms-vscode-remote.remote-ssh@3.4.5",
                    "2.3.4\nsha",
                    "jeanp413.open-remote-ssh@4.5.6",
                ],
            ),
        ):
            host.linux_editors()
            run.assert_any_call(
                "code", "--install-extension", "ms-vscode-remote.remote-ssh@3.4.5", "--force"
            )
            vsix = run.call_args.args[2]
            self.assertEqual(run.call_args.args, ("codium", "--install-extension", vsix, "--force"))
            self.assertFalse(vsix.parent.exists())
            for editor in ("code", "codium"):
                for result in (["1.0.1"], ["1.0.0", "other-extension@1.2.3"]):
                    with (
                        patch.object(host, "output", side_effect=result),
                        self.assertRaises(ValueError),
                    ):
                        host.verify_editor(editor, "1.0.0", "1.2.3")


if __name__ == "__main__":
    unittest.main()
