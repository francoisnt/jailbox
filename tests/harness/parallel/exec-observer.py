from pathlib import Path
import sys
import unittest

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer


class Exec(Observer):
    def test_binary(self):
        self.check_probe("exec", b"binary\0input\xff\n")


if __name__ == "__main__":
    unittest.main()
