from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle import worker


class Evidence(Observer):
    def test_progress(self):
        run = self.root
        a = run / "worker-1"
        b = run / "worker-2"
        a.mkdir()
        b.mkdir()
        (run / "expected-fixed").write_text(
            "absent.up\nabsent.stop\ntrace.up.false\ntrace.stop.false\nfailed-new-container-cleanup\n"
        )
        self.assertEqual(worker.label(run, "absent.up"), "CASE [matrix 1/2] absent.up")
        self.assertEqual(worker.label(run, "trace.up.false"), "CASE [discovery 1/2] trace.up.false")
        self.assertEqual(
            worker.label(run, "failed-new-container-cleanup"),
            "CASE [targeted failures 1/1] failed-new-container-cleanup",
        )
        self.assertIn("0/5 known completed", worker.progress(run))
        (b / "expected-faults").write_text(
            "interrupt.up.false.1.before\ninterrupt.up.false.1.barrier\n"
        )
        self.assertEqual(
            worker.label(run, "interrupt.up.false.1.barrier"),
            "CASE [interruptions up/false 2/2] interrupt.up.false.1.barrier",
        )
        (b / "cases").write_text("absent.up|2\ninterrupt.up.false.1.before|3\n")
        self.assertEqual(
            worker.progress(run),
            "2/7 known completed | matrix 1/2 | discovery 0/2 | interruptions 1/2 known (discovering) | targeted 0/1",
        )
        (a / "cases").write_text("trace.up.false|1\ntrace.stop.false|1\n")
        self.assertEqual(
            worker.progress(run),
            "4/7 completed | matrix 1/2 | discovery 2/2 | interruptions 1/2 | targeted 0/1",
        )
        with self.assertRaises(ValueError):
            worker.label(run, "nonexistent")

    def test_commands(self):
        f = self.f
        f.case = self.root / "interrupt.clean"
        f.case.mkdir()
        for i, text in enumerate(("setup", "removed image abc123", "image not known"), 1):
            code = 42 if i == 3 else 0
            self.assertEqual(
                f.capture("sh", "-c", 'echo "$1"; exit "$2"', "_", text, str(code)).returncode, code
            )
            path = f.case / f"command.{i:04d}"
            self.assertTrue(path.read_text().endswith(text + "\n"))
            self.assertEqual(path.read_bytes(), (f.case / "command").read_bytes())
        f.case = self.root / "running.up"
        f.case.mkdir()
        f.capture("echo", "second case")
        self.assertIn("image not known", (self.root / "interrupt.clean/command").read_text())
        self.assertIn("second case", (f.case / "command").read_text())
        index = (self.root / "command-index.tsv").read_text()
        self.assertIn("\texit=42\n", index)
        for line in index.splitlines():
            path, detail = line.split("\t")
            self.assertTrue((self.root / path).is_file() and detail)
        self.assertIn("setup", (self.root / "interrupt.clean/command.0001").read_text())


if __name__ == "__main__":
    unittest.main()
