import os
from pathlib import Path
import sys
import subprocess
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import attachment


class Terminal(unittest.TestCase):
    def test_profile_contents(self):
        script = attachment.LIB / "sandbox/shell-profile.sh"
        for kind in ("absent", "regular", "symlink"):
            with self.subTest(kind=kind), tempfile.TemporaryDirectory() as home:
                profile = Path(home) / ".bash_profile"
                if kind == "regular":
                    profile.write_bytes(b"original")
                elif kind == "symlink":
                    profile.symlink_to("missing")
                env = dict(os.environ, HOME=home)
                subprocess.run(["bash", script, "install"], env=env, check=True)
                self.assertFalse(os.path.lexists(profile))
                profile.write_text("temporary")
                subprocess.run(["bash", script, "restore"], env=env, check=True)
                if kind == "absent":
                    self.assertFalse(os.path.lexists(profile))
                elif kind == "regular":
                    self.assertEqual(profile.read_bytes(), b"original")
                else:
                    self.assertEqual(os.readlink(profile), "missing")

    def test_scope_and_restoration(self):
        for stage in ("debian", "egress", "frontend"):
            for failure in (False, True):
                with (
                    self.subTest(stage=stage, failure=failure),
                    tempfile.TemporaryDirectory() as directory,
                ):
                    project = Path(directory)
                    (project / "config").mkdir()
                    config = project / "config/runtime.conf"
                    config.write_text("example.com")
                    calls = []

                    def run(args, **kwargs):
                        calls.append(args)
                        if failure and "--exercise" in args:
                            raise subprocess.CalledProcessError(7, args)
                        if "printf" in args:
                            data = b"".join(
                                x.encode() + b"\0" for x in args[args.index("printf") + 2 :]
                            )
                        else:
                            data = kwargs.get("input", b"")
                        return subprocess.CompletedProcess(
                            args, int("touch" in args), data, b"jailbox stop"
                        )

                    with (
                        patch.object(
                            attachment, "read_proxy", return_value="http://10.0.0.2:8888"
                        ) as read_proxy,
                        patch.object(subprocess, "run", side_effect=run),
                    ):
                        try:
                            attachment.exercise(
                                project, "sandbox", str(project / "output"), stage, "image"
                            )
                        except subprocess.CalledProcessError as exc:
                            self.assertTrue(failure)
                            self.assertEqual(exc.returncode, 7)
                            self.assertEqual(calls[-1][-1], "restore")
                        else:
                            self.assertFalse(failure)
                    if stage == "egress":
                        env = read_proxy.call_args.args[-1]
                        self.assertEqual(
                            {
                                k: v
                                for k, v in env.items()
                                if k.startswith("JAILBOX_CONFIG_EGRESS_ALLOW_")
                            },
                            {
                                "JAILBOX_CONFIG_EGRESS_ALLOW_0": "*.ipify.org",
                                "JAILBOX_CONFIG_EGRESS_ALLOW_1": "example.com",
                                "JAILBOX_CONFIG_EGRESS_ALLOW_2": "*.wild.test",
                            },
                        )
                    self.assertEqual(config.read_text(), "example.com")
                    terminals = [
                        args for args in calls if "shell" in args and "--expect" not in args
                    ]
                    self.assertEqual(len(terminals), 1 if stage == "frontend" else 2)
                    self.assertIn("--exercise", terminals[-1])
                    self.assertIn("http://10.0.0.2:8888", terminals[-1])
                    self.assertEqual("--startup-only" in terminals[-1], stage == "frontend")
                    self.assertEqual(
                        [args[-1] for args in calls if args[0] == "podman" and "bash" in args],
                        ["install", "restore"],
                    )


if __name__ == "__main__":
    unittest.main()
