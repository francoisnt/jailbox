import os
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools, ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from dependency_sources import editor_versions


class Versions(Tools):
    def test_services(self):
        self.install("curl", "dependency-updates.py")
        self.env.update(PATH=self.path, VERIFY_RETRIES="1")
        with patch.dict(os.environ, self.env):
            self.assertEqual(
                editor_versions(),
                {
                    "REMOTE_SSH_VERSION": "0.1.0",
                    "CODIUM_VERSION": "1.0.2",
                    "OPEN_REMOTE_SSH_VERSION": "0.2.0",
                    "CODE_VERSION": "1.1.0",
                },
            )
        for service, label in [
            ("github", "VSCodium GitHub releases"),
            ("code", "VS Code update API"),
            ("marketplace", "VS Code Marketplace Remote SSH"),
            ("openvsx", "Open VSX Open Remote SSH"),
        ]:
            for key, message in [
                ("FAIL_SERVICE", f"could not fetch {label} version"),
                ("BAD_SERVICE", f"{label} returned a response without a valid version"),
            ]:
                result = self.command(
                    sys.executable, ROOT / "scripts/plan-updates.py", status=1, env={key: service}
                )
                self.assertFalse(result.stdout)
                self.assertIn(message.encode(), result.stderr)
                if key == "FAIL_SERVICE":
                    self.assertIn(b"403", result.stderr)


if __name__ == "__main__":
    unittest.main()
