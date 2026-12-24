import sys
from pathlib import Path
import subprocess
import tempfile
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from shell_connection import proxy, read_proxy

PREFIX = b"ssh_config\t/tmp/config\0ssh_host\tfixture\0remote_path\t/home/jailbox/project\0project_id\t012345abcdef\0"


class Proxy(unittest.TestCase):
    def test_records(self):
        for url in (b"http://10.241.33.2:8888", b"http://999.1.2.3:8888", b""):
            data = PREFIX + b"proxy_url\t" + url + b"\0"
            self.assertEqual(proxy(data), url.decode())
            self.assertEqual(proxy(data + b"future_field\topaque\tvalue\n\0"), url.decode())
        for bad in (
            b"http://10.241.33.2:8888\n",
            b"\n",
            b"http://10.241.33.2:8888\nevil",
            b"not-a-url",
            b"http://10.241.33.2:9999",
        ):
            with self.assertRaisesRegex(ValueError, "invalid connection proxy URL"):
                proxy(PREFIX + b"proxy_url\t" + bad + b"\0")
        for suffix in (
            b"",
            b"proxy_url",
            b"proxy_url\t",
            b"proxy_url\thttp://10.241.33.2:8888",
            b"proxy_url\t\0proxy_url\t\0",
            b"proxy_url\t\0future\tvalue",
            b"BadName\tvalue\0",
            b"future\tvalue\0proxy_url\t\0",
            b"proxy_url\t\0BadName\tvalue\0",
        ):
            with self.assertRaises(ValueError):
                proxy(PREFIX + suffix)
        for data in (b"", b"proxy_url\t\0"):
            with self.assertRaises(ValueError):
                proxy(data)

    def test_failed_producer(self):
        with tempfile.TemporaryDirectory() as directory:
            cli = Path(directory) / "cli"
            output = Path(directory) / "records"
            for url in (b"", b"http://10.241.33.2:8888"):
                data = PREFIX + b"proxy_url\t" + url + b"\0"
                cli.write_text(
                    f"#!{sys.executable}\nimport sys\nsys.stdout.buffer.write({data!r})\nsys.exit(42)\n"
                )
                cli.chmod(0o755)
                with self.assertRaises(subprocess.CalledProcessError):
                    read_proxy(directory, cli, output)
                self.assertEqual(output.read_bytes(), data)


if __name__ == "__main__":
    unittest.main()
