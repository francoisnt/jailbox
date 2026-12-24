from pathlib import Path
import sys
import unittest
import shutil
import subprocess
from unittest.mock import Mock, patch
import time

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle import observe


class Streams(Observer):
    def install(self, source):
        f = self.f
        f.cli.parent.mkdir()
        shutil.copy(ROOT / "tests/fixtures" / source, f.cli)
        f.cli.chmod(0o755)
        return f

    def test_barrier(self):
        f = self.install("lifecycle-matrix/barrier.py")
        with f.settings(TOKEN="ready"):
            result = f.capture(f.cli, "up", barrier=True)
            self.assertEqual(result.returncode, 137)
            self.assertEqual(result.stdout, "output ready\n")
        for token, error, status in (
            ("wrong", "invalid barrier", 137),
            ("early", "not reached", 7),
            ("timeout", "timed out", 137),
        ):
            with (
                f.settings(TOKEN=token),
                patch("lifecycle.processes.BARRIER_TIMEOUT", 2 if token == "timeout" else 10),
                self.assertRaisesRegex(AssertionError, error),
            ):
                f.capture(f.cli, "up", barrier=True)
            name = f"command.{f.sequence:04d}"
            data = (f.case / name).read_text()
            self.assertIn("output " + token, data)
            self.assertEqual((f.case / "command").read_text(), data)
            self.assertTrue(
                (f.log / "command-index.tsv").read_text().endswith(f"{name}\texit={status}\n")
            )
            self.assertIsNone(f.cancel.foreground)

    def test_barrier_stops_descendants(self):
        f = self.install("lifecycle-matrix/barrier.py")
        with f.settings(TOKEN="writer"):
            f.capture(f.cli, "up", barrier=True)
        writes = f.project / "writes"
        before = writes.read_bytes()
        time.sleep(0.3)
        self.assertEqual(writes.read_bytes(), before)

    def test_streams(self):
        f = self.install("worker-stdin-cli.py")
        observe.probe(f, "initial", "exec", "allow")
        observe.shell(f, "initial", "allow")
        one = b"first\0binary\xff\n"
        two = b"second\0binary\xfe\n"
        with f.start(
            [f.cli, "exec", "cat"], stdin=subprocess.PIPE, stdout=subprocess.PIPE
        ) as first:
            self.assertEqual(f.run(f.cli, "exec", "cat", input=two).stdout, two)
            self.assertEqual(first.communicate(one)[0], one)
            self.assertEqual(first.returncode, 0)
        self.assertEqual(
            f.run(f.cli, "exec", "bash", "-s", input=b"exit 42\n", check=False).returncode, 42
        )
        f.podman = Mock(return_value="10.240.57.0/24")
        for key in ("http_proxy", "https_proxy", "all_proxy", "no_proxy"):
            f.env[key] = f.env[key.upper()] = {"no_proxy": "localhost", "all_proxy": ""}.get(
                key, "http://10.240.57.2:8888"
            )
        observe.proxy_environment(f)
        f.env["HTTP_PROXY"] = "http://wrong:8888"
        with self.assertRaises(subprocess.CalledProcessError):
            observe.proxy_environment(f)


if __name__ == "__main__":
    unittest.main()
