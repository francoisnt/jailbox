from pathlib import Path
import sys
import unittest
import json

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools, ROOT


class Go(Tools):
    def setUp(self):
        super().setUp()
        self.series = self.command("bash", ROOT / "scripts/go-series.sh").stdout.decode().strip()
        self.next = int(self.series.split(".")[1]) + 1
        self.file = self.root / "listing.json"
        self.env["GO_RELEASE_LISTING"] = str(self.file)

    def listing(self, *versions):
        self.file.write_text(json.dumps([dict(version="go" + v, stable=True) for v in versions]))

    def resolve(self, *args, status=0):
        result = self.command("bash", ROOT / "scripts/go-version.sh", *args, status=status)
        return (result.stderr if status else result.stdout).decode().strip()

    def test_stable(self):
        self.listing(f"1.{self.next}.3", self.series + ".9")
        self.assertEqual(self.resolve(), self.series + ".9")
        newest = f"1.{self.next + 1}"
        self.listing(newest + ".0", f"1.{self.next}.4")
        self.file.write_text(
            json.dumps(
                [
                    *json.loads(self.file.read_text()),
                    dict(version="go" + self.series + ".9", stable=False),
                ]
            )
        )
        error = self.resolve(status=3)
        self.assertIn(f"Go {self.series} is no longer supported", error)
        self.assertIn(f"go{newest}.0, go1.{self.next}.4", error)
        self.assertEqual(self.resolve("--newest-series"), newest)
        self.listing("1.9.1", "1.10.0")
        self.assertEqual(self.resolve("--newest-series"), "1.10")
        self.listing()
        self.resolve("--newest-series", status=None)
        self.resolve(status=1)
        self.file.write_text("not json")
        self.resolve(status=1)
        self.file.unlink()
        self.resolve(status=1)

    def test_explicit(self):
        version = f"1.{self.next}"
        mod = self.put("newer.mod", f"module example\n\ngo {version}.0\n")
        self.listing(version + ".3", self.series + ".9")
        self.assertEqual(self.resolve("--go-mod", mod), version + ".3")
        unlisted = self.put("unlisted.mod", f"module example\n\ngo 1.{self.next + 2}\n")
        self.assertIn(f"update {unlisted}", self.resolve("--go-mod", unlisted, status=3))
        self.file.unlink()
        self.assertEqual(self.resolve("--go-mod", mod, version + ".7"), version + ".7")
        self.resolve("--go-mod", status=None)
        self.assertEqual(self.resolve(self.series + ".12"), self.series + ".12")
        for bad in (version + ".0", self.series, self.series + ".x", "go" + self.series + ".1"):
            self.resolve(bad, status=None)

    def test_directives(self):
        valid = {"1.27": "1.27", "1.27.0": "1.27", "1.28.3\n\ntoolchain go1.28.5": "1.28"}
        for value in (*valid, "1.28rc1", "2", "1.027", "1.27.x"):
            mod = self.put("go.mod", "module example\n\ngo " + value + "\n")
            result = self.command(
                "bash", ROOT / "scripts/go-series.sh", mod, status=0 if value in valid else None
            )
            if value in valid:
                self.assertEqual(result.stdout.decode().strip(), valid[value])


if __name__ == "__main__":
    unittest.main()
