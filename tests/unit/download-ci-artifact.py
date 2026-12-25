"""Download to a private file and publish only a verified artifact."""

from pathlib import Path
import sys
import unittest
from zipfile import ZipFile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools


class Download(Tools):
    def test_download(self):
        self.copy("scripts/download-ci-artifact.py")
        self.install("curl", "artifact-curl.py")
        source = self.root / "archive"
        self.env.update(PATH=self.path, ARCHIVE=str(source))
        folder = self.project / "output"
        folder.mkdir()
        output = folder / "old file.zip"
        output.write_bytes(b"previous")
        for repo, number in [("bad", "1"), ("org/project", "0"), ("org/project", "1/2")]:
            self.script("download-ci-artifact", repo, number, output, status=2)
        args = ("download-ci-artifact", "org/project", "42", output)
        with ZipFile(source, "w") as bundle:
            bundle.writestr("logs/one", b"test log")
        valid = source.read_bytes()
        for data, status in [
            (valid, "22"),
            (b"broken", "0"),
            (valid.replace(b"test log", b"bad data"), "0"),
        ]:
            source.write_bytes(data)
            result = self.script(*args, status=1, DOWNLOAD_STATUS=status)
            self.assertNotIn(str(self.project).encode(), result.stderr)
            self.assertNotIn(b"artifact.zip", result.stderr)
            if status == "22":
                self.assertIn(b"HTTP 500", result.stderr)
                self.assertIn(b"curl exited with status 22", result.stderr)
            self.assertEqual(output.read_bytes(), b"previous")
            self.assertEqual(list(folder.iterdir()), [output])
        source.write_bytes(valid)
        result = self.script(*args[:-1], folder, status=1)
        self.assertIn(b"could not save artifact", result.stderr)
        self.assertNotIn(str(self.project).encode(), result.stderr)
        self.assertNotIn(b"artifact.zip", result.stderr)
        self.script(*args, status=143, INTERRUPT_DOWNLOAD="1")
        self.assertEqual(output.read_bytes(), b"previous")
        self.assertEqual(list(folder.iterdir()), [output])
        self.script(*args)
        self.assertEqual(output.read_bytes(), valid)
        self.assertEqual(output.stat().st_mode & 0o777, 0o600)


if __name__ == "__main__":
    unittest.main()
