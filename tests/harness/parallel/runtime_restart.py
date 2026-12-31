from pathlib import Path
import sys
import unittest
import subprocess
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from wrapper_fixture import Wrapper
from runtime_security import restart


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


if __name__ == "__main__":
    unittest.main()
