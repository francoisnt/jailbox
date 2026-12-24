from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools, ROOT


class Versions(Tools):
    def test_services(self):
        self.install("curl", "dependency-updates.py")
        self.env.update(PATH=self.path, VERIFY_RETRIES="1")
        script = ROOT / "scripts/resolve-updates.sh"
        lines = self.command("bash", script, "--editors").stdout.splitlines()
        self.assertEqual(len(lines), 4)
        self.assertIn(b"CODIUM_VERSION=1.0.2", lines)
        self.assertIn(b"OPEN_REMOTE_SSH_VERSION=0.2.0", lines)
        self.command("bash", script, "--images", status=None)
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
                result = self.command("bash", script, "--editors", status=None, env={key: service})
                self.assertFalse(result.stdout)
                self.assertIn(message.encode(), result.stderr)
                if key == "FAIL_SERVICE":
                    self.assertIn(b"403", result.stderr)


if __name__ == "__main__":
    unittest.main()
