from pathlib import Path
import sys
import unittest
import os
import subprocess
import zipfile
from unittest.mock import patch, call

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from wrapper_fixture import Wrapper
from stages import ROOT, worker
import wrapper_images


class Programs(Wrapper):
    def test_failure(self):
        with (
            patch.object(
                sys, "argv", ["runner", "--worker", "debian", str(self.root), "", "contract"]
            ),
            patch("wrapper_images.capture", return_value=1),
            patch("subprocess.run") as run,
        ):
            (self.root / "debian.build.log").touch()
            self.assertEqual(worker(wrapper_images.build), 1)
            self.assertEqual((self.root / "debian.counts").read_text().strip(), "0 1")
            self.assertEqual(
                run.call_args_list.count(
                    call(["podman", "rm", "jailbox-test-debian-ctr"], capture_output=True)
                ),
                2,
            )

    def test_proxy(self):
        home = self.root / "home"
        home.mkdir(mode=0o700)
        env = dict(os.environ, HOME=str(home))

        def check(*args):
            return subprocess.run(
                ["bash", ROOT / "tests/lib/sandbox/check-managed-proxy.sh", *args], env=env
            ).returncode

        self.assertEqual(check("absent"), 0)
        url = "http://127.0.0.1:8888"
        subprocess.run(
            [ROOT / "src/libexec/native/jailbox-container", "dev", "downloader", "enable", url],
            env=env,
            check=True,
        )
        for name in ("curl", "wget"):
            self.assertEqual(check(name, url), 0)
            self.assertNotEqual(check(name, "http://wrong:8888"), 0)
        self.assertNotEqual(check("absent"), 0)

    def test_proof(self):
        archive = self.root / "proof extension.vsix"
        subprocess.run(
            [
                sys.executable,
                ROOT / "tests/lib/editor/build-proof-vsix.py",
                ROOT / "tests/e2e/fixtures/proof-extension",
                archive,
            ],
            check=True,
        )
        with zipfile.ZipFile(archive) as data:
            self.assertIsNone(data.testzip())


if __name__ == "__main__":
    unittest.main()
