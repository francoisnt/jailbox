from pathlib import Path
import sys
import unittest
from unittest.mock import Mock, patch, call

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle import rows
from health_variants import damaged


class Health(Observer):
    def test_health(self):
        f = self.f
        for copies in (0, 2):
            with self.assertRaises(ValueError):
                damaged(["--read-only"] * copies, "rootfs", f.project, self.root / "socket-source")
        f.generation.mkdir(parents=True)
        receipt = f.generation / "container-id"
        for remove in (False, True):
            f.case = self.root / str(remove)
            f.case.mkdir()
            replays = []
            signals = []

            def engine(*args):
                if args[0] == "container":
                    return "\n".join(
                        [
                            "podman",
                            "run",
                            "--read-only",
                            "--cap-drop=ALL",
                            "--security-opt=no-new-privileges",
                            "--security-opt",
                            "mask=/home/jailbox/project/writable-lane/hidden:/home/jailbox/project/writable-file",
                            "-v",
                            f"{f.project}/writable-lane:/home/jailbox/project/writable-lane:Z,rw,rprivate",
                            "-v",
                            f"{f.project}/attachment-policy:/home/jailbox/project/attachment-policy:Z,ro,rprivate",
                            "image",
                        ]
                    )
                if args[0] == "rm" and remove:
                    receipt.unlink()
                if args[0] == "run":
                    self.assertFalse(receipt.exists())
                    receipt.touch()
                    replays.append(" ".join(args))
                if args[0] == "kill":
                    signals.append(args)

            f.podman = engine
            f.construct = Mock(side_effect=lambda *a: receipt.touch())
            f.expect = Mock()
            f.marker = Mock()

            def observe(_, phase, *args, snapshots):
                self.assertTrue(snapshots)
                (f.case / (phase + ".connection.stderr")).write_text("jailbox stop")

            with patch.object(rows, "observe", side_effect=observe) as observed:
                rows.health(f)
                self.assertEqual(observed.call_count, 25)
                observed.assert_any_call(f, "health-upstream", "running", "allow", snapshots=True)
            self.assertEqual(f.construct.call_count, 13)
            self.assertEqual(f.expect.call_args_list, [call("stop"), call("up")] * 12)
            self.assertEqual(f.marker.call_args_list, [call("keep")] * 12)
            self.assertEqual((len(replays), len(signals)), (10, 2))
            for target in (
                "--read-only=false",
                "--cap-drop=CHOWN",
                "attachment-policy:Z,rw,rprivate",
                "/run/podman/podman.sock:ro,Z",
                "writable-lane:Z,ro,rprivate",
                "writable-lane/protected/extra:Z,rw,rprivate",
                "mask=/proc/kcore",
                "hidden/data:Z,rw,rprivate",
                "writable-file:ro,Z,rprivate",
            ):
                self.assertIn(target, "\n".join(replays))
            self.assertEqual(sum("--security-opt=no-new-privileges" in s for s in replays), 9)
            times = {}
            for line in (f.case / "health-times").read_text().splitlines():
                variant, phase, stamp = line.split("|")
                self.assertGreater(float(stamp), 0)
                times.setdefault(variant, []).append(phase)
            self.assertEqual(len(times), 13)
            for variant, phases in times.items():
                self.assertEqual(
                    phases,
                    ["setup", "damage", "observe"]
                    + ([] if variant == "upstream" else ["stop", "relaunch", "verify"])
                    + ["end"],
                )


if __name__ == "__main__":
    unittest.main()
