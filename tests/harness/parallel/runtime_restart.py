from pathlib import Path
import sys
import unittest
import subprocess
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from wrapper_fixture import Wrapper
from runtime_security import lanes, restart


class Restart(Wrapper):
    def test_retry(self):
        config = self.root / "config"
        config.write_text("Port 22231\n")
        bind = "pasta failed: Failed to bind port 22231 (Address already in use)"
        for error, repeats, success in [
            (bind, 2, True),
            (bind, 10, False),
            ("storage unavailable", 1, False),
            (bind.replace("22231", "22232"), 1, False),
        ]:
            results = [subprocess.CompletedProcess([], 125, "", error)] * repeats + [
                subprocess.CompletedProcess([], 0)
            ]
            with patch("subprocess.run", side_effect=results) as run, patch("time.sleep"):
                if success:
                    restart("test", config)
                else:
                    with self.assertRaisesRegex(RuntimeError, "could not restart fixture"):
                        restart("test", config)
                self.assertEqual(run.call_count, repeats + int(success))

    def test_cleanup(self):
        for case in ("exposed", "mask", "blocked", "image"):
            folder = self.root / f"case-{case}"
            project_root = folder / "tmpfixture_"
            project_root.mkdir(parents=True)
            removals = []

            def simulate(*args, **kw):
                if args[0] != "podman":
                    return original(*args, **kw)
                if args[1] == "container" and case in ("exposed", "blocked"):
                    return "/project/lane/Containerfile"
                if args[1] == "exec" and "--" in args and case == "mask":
                    raise subprocess.CalledProcessError(1, args)
                if args[1] in ("rm", "image"):
                    self.assertTrue(any(folder.glob("*/project")))
                    self.assertTrue(any(folder.glob("*/transport/ssh")))
                    removals.append(" ".join(args[1:]))
                    if (case == "blocked" and "--ignore" in args) or (
                        case == "image" and args[1] == "image"
                    ):
                        raise subprocess.CalledProcessError(87, args)
                return ""

            original = self.stage.run
            with (
                patch("tempfile.mkdtemp", return_value=str(project_root)),
                patch.object(self.stage, "run", simulate),
                self.assertRaises((AssertionError, subprocess.CalledProcessError)) as caught,
            ):
                lanes(self.stage, "test-image", "1000")
            name = (self.root / "container").read_text()
            image = (self.root / "image").read_text()
            self.assertRegex(image, r"^jailbox-writable-[a-z0-9]+-dev$")
            expected = [f"rm -f --time 0 {name}"] * (5 if case == "image" else 1) + [
                f"rm -f --time 0 --ignore {name}"
            ]
            if case != "blocked":
                expected.append(f"image rm --ignore {image}")
            self.assertEqual(removals, expected)
            if case in ("blocked", "image"):
                if case == "image":
                    self.assertEqual(caught.exception.returncode, 87)
                self.assertTrue(any(folder.iterdir()))
            else:
                self.assertFalse(any(folder.iterdir()))
            if case != "image":
                error = caught.exception
                self.assertIn(
                    "hidden exact under writable parent"
                    if case == "mask"
                    else "re-exposing overlay",
                    str(error),
                )


if __name__ == "__main__":
    unittest.main()
