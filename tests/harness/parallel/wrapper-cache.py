from pathlib import Path
import sys
import unittest
import os
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from wrapper_fixture import Wrapper
from wrapper_images import build


class Cache(Wrapper):
    def test_context(self):
        with (
            patch("wrapper_images.contract"),
            patch.object(self.stage, "run", return_value=f"{1:064d}"),
        ):
            for mode in ("prepare", "contract", "failure"):
                log = self.root / "builds"
                log.touch()
                if mode == "failure":
                    with (
                        patch.dict(os.environ, BUILD_FAILURE="yes"),
                        self.assertRaises(RuntimeError),
                    ):
                        build(self.stage, mode)
                else:
                    build(self.stage, mode)
                expected = ["canonical"] if mode == "prepare" else ["restrictive", "canonical"]
                self.assertEqual(log.read_text().splitlines(), expected)
                log.unlink()


if __name__ == "__main__":
    unittest.main()
