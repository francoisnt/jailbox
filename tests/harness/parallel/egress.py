from pathlib import Path
import sys
import subprocess
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import egress


class Network(unittest.TestCase):
    def test_denials(self):
        replies = [
            (0, "", ""),
            (2, "", ""),
            (0, "", ""),
            (0, "", ""),
            (6, "", ""),
            (1, "", "Network is unreachable"),
            (0, "403", ""),
            (56, "403", ""),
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
            (6, (0, "502", "")),
            (7, (56, "000", "")),
            (7, (255, "403", "")),
        ]:
            with self.subTest(index=index, reply=reply), self.assertRaises(RuntimeError):
                check([*replies[:index], reply, *replies[index + 1 :]])


if __name__ == "__main__":
    unittest.main()
