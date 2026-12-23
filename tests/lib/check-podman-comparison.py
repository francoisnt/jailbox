"""Exercise the comparison without an engine or live resources."""

import subprocess
import sys
import unittest
from unittest.mock import patch

import podman_comparison as comparison
from health_variants import damaged


class Comparison(unittest.TestCase):
    def setUp(self):
        self.cid = "a" * 64
        self.data = {
            "Name": "probe",
            "State": {"Running": False},
            "HostConfig": {"ReadonlyRootfs": True, "SecurityOpt": ["no-new-privileges"]},
            "BoundingCaps": [],
            "EffectiveCaps": None,
            "Mounts": [
                {"Destination": "/home/jailbox/project/writable-lane", "RW": True},
                {"Destination": "/home/jailbox/project/writable-lane/protected", "RW": False},
            ],
            "Config": {
                "CreateCommand": [
                    "podman",
                    "create",
                    "--security-opt",
                    "mask=/home/jailbox/project/writable-file:/home/jailbox/project/writable-lane/hidden",
                ]
            },
        }

    def test_matches_matrix_fixtures(self):
        expected = [f"health-{case}" for case in comparison.CASES]
        expected.extend(["health-ssh", "health-proxy", "health-upstream"])
        self.assertCountEqual(sys.stdin.read().splitlines(), expected)

    def test_target_must_be_the_only_defect(self):
        comparison.check(self.data, "healthy")
        with self.assertRaises(AssertionError):
            comparison.check(self.data, "rootfs")
        self.data["HostConfig"]["ReadonlyRootfs"] = False
        comparison.check(self.data, "rootfs")
        self.data["Mounts"][1]["RW"] = True
        with self.assertRaises(AssertionError):
            comparison.check(self.data, "rootfs")

    def test_changes_are_isolated_and_require_a_target(self):
        args = ["--read-only", "--cap-drop=ALL", "image"]
        for variant, expected in [
            ("rootfs", ["--read-only=false", "--cap-drop=ALL", "image"]),
            ("capabilities", ["--read-only", "--cap-drop=CHOWN", "image"]),
        ]:
            self.assertEqual(damaged(args, variant, None, None), expected)
        self.assertEqual(args, ["--read-only", "--cap-drop=ALL", "image"])
        for bad in ([], ["--read-only", "--read-only"]):
            with self.assertRaises(ValueError):
                damaged(bad, "rootfs", None, None)

    def test_only_created_probe_is_removed(self):
        failure = subprocess.CalledProcessError(125, "podman")
        for stage in ("success", "create", "inspect", "wrong-name", "check", "cleanup"):
            with (
                self.subTest(stage=stage),
                patch.object(subprocess, "check_output", return_value=self.cid) as create,
                patch.object(comparison, "inspect", return_value=self.data) as inspect,
                patch.object(subprocess, "run") as remove,
            ):
                self.data["Name"] = "other" if stage == "wrong-name" else "probe"
                if stage == "create":
                    create.side_effect = failure
                if stage == "inspect":
                    inspect.side_effect = failure
                if stage == "cleanup":
                    remove.side_effect = failure
                args = (
                    "probe",
                    ["--name", "probe", "image"],
                    "rootfs" if stage == "check" else "healthy",
                )
                if stage == "success":
                    comparison.probe(*args)
                else:
                    error = AssertionError if stage in ("wrong-name", "check") else type(failure)
                    with self.assertRaises(error):
                        comparison.probe(*args)
                if stage == "create":
                    inspect.assert_not_called()
                    remove.assert_not_called()
                else:
                    inspect.assert_called_once_with(self.cid)
                    remove.assert_called_once_with(["podman", "rm", self.cid], check=True)


if __name__ == "__main__":
    unittest.main()
