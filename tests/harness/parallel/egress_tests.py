from pathlib import Path
import sys
import subprocess
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import egress


class Network(unittest.TestCase):
    def test_listener(self):
        address = "10.240.1.2:8888"

        def check(*addresses):
            sockets = "".join(f"tcp 0 0 {addr} 0.0.0.0:* LISTEN\n" for addr in addresses)
            with patch.object(
                subprocess, "run", return_value=subprocess.CompletedProcess([], 0, sockets)
            ):
                egress.verify_listener("proxy", "http://" + address)

        check(address, "0.0.0.0:22")
        for listeners in ((), ("0.0.0.0:8888",), (address, "10.0.0.2:8888"), (address, ":::8888")):
            with self.subTest(listeners=listeners), self.assertRaises(RuntimeError):
                check(*listeners)

    def test_denials(self):
        replies = [
            (0, "", ""),
            (2, "", ""),
            (0, "", ""),
            (0, "", ""),
            (6, "", ""),
            (1, "", "Network is unreachable"),
            (0, "192.0.2.1", ""),
            *[(0, "HTTP/1.1 403 Filtered\n", "")] * 3,
            *[(56, "403", "")] * 3,
        ]

        def check(results):
            calls = [
                subprocess.CompletedProcess([], status, out, err) for status, out, err in results
            ]
            with patch.object(subprocess, "run", side_effect=calls) as run:
                egress.verify("config", "host")
                self.assertEqual(run.call_count, len(calls))

        check(replies)
        for index, reply in [
            (0, (127, "", "")),
            (1, (255, "", "")),
            (1, (0, "", "")),
            (2, (7, "", "")),
            (3, (1, "", "")),
            (4, (28, "", "")),
            (5, (1, "", "Connection refused")),
            (6, (22, "", "")),
            (7, (0, "HTTP/1.1 502 Bad Gateway\n", "")),
            (8, (0, "HTTP/1.1 403 Forbidden\n", "")),
            (9, (0, "HTTP/1.1 200 OK\n", "")),
            (10, (56, "000", "")),
            (10, (255, "403", "")),
            (11, (56, "502", "")),
            (12, (0, "200", "")),
        ]:
            with self.subTest(index=index, reply=reply), self.assertRaises(RuntimeError):
                check([*replies[:index], reply, *replies[index + 1 :]])


if __name__ == "__main__":
    unittest.main()
