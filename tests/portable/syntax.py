"""Include test fixtures in the release shell syntax checks."""

from pathlib import Path
import sys

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/lib"))
import shell_syntax


def check():
    shell_syntax.check("tests")


if __name__ == "__main__":
    check()
