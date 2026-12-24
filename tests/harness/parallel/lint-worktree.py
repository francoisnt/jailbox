from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
from lint_fixture import Lint, BASH, BROKEN


class Worktree(Lint):
    def test_selection(self):
        self.copy("scripts/lib/lint-worktree.py")
        for name in (
            "scripts/staged.sh",
            "scripts/unstaged.sh",
            "scripts/deleted.sh",
            "scripts/old.sh",
            "src/jailbox",
        ):
            self.put(name, BASH)
        self.put("scripts/unchanged.sh", BROKEN)
        self.put(".gitignore", "ignored.sh\n")
        self.git("init", "-q")
        self.git("add", ".")
        self.git("commit", "-qm", "baseline")
        self.assertIn("no changed shell files", self.lint("--worktree", record=True))
        self.assertFalse(self.calls.exists())
        staged = self.put("scripts/staged.sh", BASH + "# staged\n")
        self.git("add", staged)
        self.put("scripts/unstaged.sh", BASH + "# unstaged\n")
        self.git("mv", "scripts/old.sh", "scripts/new name.sh")
        (self.project / "scripts/deleted.sh").unlink()
        self.put("src/jailbox", BASH + "# changed entrypoint\n")
        self.put("src/host/new.sh", "#!/bin/bash\nvalue=unused\n")
        portable = self.put("src/container/runtime/bin/portable", "#!/bin/sh\ntrue\n")
        self.copy("tests/run")
        new = self.put("tests/untracked.sh", BASH)
        self.put("ignored.sh", BROKEN)
        self.put("README.md", "documentation\n")
        self.lint("--worktree", record=True)
        calls = self.calls.read_text()
        for value in (
            "scripts/staged.sh",
            "scripts/unstaged.sh",
            "scripts/new name.sh",
            "--check-sourced --external-sources --shell=bash -- src/jailbox",
            "--exclude=SC2034,SC2329 -- src/host/new.sh",
            "--shell=sh -- src/container/runtime/bin/portable",
            "tests/untracked.sh",
        ):
            self.assertIn(value, calls)
        self.assertNotRegex(calls, r"unchanged|deleted|old\.sh|ignored|README|tests/run")
        self.assertFalse(self.cache.exists())
        self.cache.parent.mkdir(parents=True, exist_ok=True)
        self.cache.write_text("unrelated")
        staged.write_text(BROKEN)
        self.git("add", staged)
        staged.write_text(BASH)
        self.lint("--worktree")
        self.assertEqual(self.cache.read_text(), "unrelated")
        new.write_text(BROKEN)
        self.assertIn("SC2086", self.lint("--worktree", success=False))
        portable.write_text("missing interpreter\n")
        self.assertIn(
            "unsupported shell shebang", self.lint("--worktree", record=True, success=False)
        )
        outside = self.root / "outside"
        outside.mkdir()
        result = self.command(
            sys.executable, self.project / "scripts/lib/lint-worktree.py", cwd=outside, status=None
        )
        self.assertIn(b"Worktree ShellCheck failed", result.stderr + result.stdout)


if __name__ == "__main__":
    unittest.main()
