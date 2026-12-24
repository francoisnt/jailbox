from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from update_fixture import Updates, COMMIT
from runner_log import ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from compatibility_history import RELEASE_FIELDS

VERSIONS = (
    "CODE_VERSION=1.1.0 REMOTE_SSH_VERSION=0.1.0 OPEN_REMOTE_SSH_VERSION=0.2.0 CODIUM_VERSION=1.0.2"
)
EDITORS = VERSIONS + " CODIUM_COMMIT=" + COMMIT


class ReleaseCheck(Updates):
    def publish(self, gate=True, history=True, version="v1.0.0"):
        if gate:
            self.copy("tests/ci/editor-gate.py")
            self.git("add", "tests/ci")
            self.git("commit", "-qm", "Add editor gate")
        self.git("tag", version)
        self.origin = self.root / "origin.git"
        self.git("init", "-q", "--bare", "-b", "master", self.origin)
        self.git("remote", "add", "origin", self.origin)
        self.git("push", "-q", "origin", "master", version)
        if history:
            folder = self.root / "history"
            self.git("init", "-q", "-b", "compatibility", folder)
            tag = self.git("rev-parse", version)
            (folder / "releases.csv").write_text(
                ",".join(RELEASE_FIELDS)
                + f"\n{version},release,{tag},2026-01-01T00:00:00Z,pass,1.0.0,1.0.1,{'c' * 40},0.1.0,0.2.0,debian:12,alpine:3.24,fedora:41,5.2,4.9,https://example.invalid/run\n"
            )
            self.git("add", "releases.csv", cwd=folder)
            self.git("commit", "-qm", "history", cwd=folder)
            self.git("push", "-q", self.origin, "compatibility", cwd=folder)
        self.issues = self.root / "issues"
        self.issues.touch()

    def plan(self, **env):
        return self.script("plan-release-check", **env)

    def remote(self, *args):
        return self.git("--git-dir=" + str(self.origin), *args)

    def report(self, status=None, **env):
        defaults = dict(
            GH_LOG=str(self.issues),
            RELEASE_TAG="v1.0.0",
            RELEASE_GO_VERSION="1.27.9",
            RELEASE_EDITORS=EDITORS,
            RUN_URL="https://example.invalid/run/1",
        )
        result = self.script("report-release-check", status=status, **(defaults | env))
        return (result.stdout + result.stderr).decode().splitlines()

    def test_no_history(self):
        self.publish(history=False)
        self.assertIn(
            b"Error: could not fetch the compatibility branch, which holds the compatibility history.",
            self.plan(status=None).stderr.splitlines(),
        )

    def test_old_gate(self):
        self.publish(gate=False, version="v0.5.2")
        result = self.plan()
        self.assertFalse(result.stdout)
        self.assertIn(b"predates tests/ci/editor-gate.py", result.stderr)

    def test_missing_gate(self):
        self.publish(gate=False)
        self.assertIn(b"missing a regular tests/ci/editor-gate.py", self.plan(status=1).stderr)

    def test_wrong_gate(self):
        path = self.put("tests/ci/editor-gate.sh", "exit 0")
        path.with_suffix(".py").symlink_to(path.name)
        self.git("add", "tests/ci")
        self.git("commit", "-qm", "Wrong entry point")
        self.publish(gate=False)
        self.assertIn(b"missing a regular tests/ci/editor-gate.py", self.plan(status=1).stderr)

    def test_incomplete_lookup_retries(self):
        self.publish()
        self.report(RELEASE_EDITORS=VERSIONS, CODE_OUTCOME="error", CODIUM_OUTCOME="error")
        self.assertIn(",error,1.1.0,1.0.2,,", self.remote("show", "compatibility:releases.csv"))
        self.assertFalse(self.issues.read_text())
        self.assertIn(b"release_editors_complete=true", self.plan().stdout)
        self.listing.write_text("invalid")
        self.assertFalse(self.plan(status=1).stdout)

    def test_targets(self):
        self.publish()

        def expected(editors, complete, **env):
            self.assertTrue(
                {
                    "release_tag=v1.0.0",
                    "release_go_version=1.27.9",
                    "release_editors=" + editors,
                    "release_editors_complete=" + complete,
                }
                <= set(self.plan(**env).stdout.decode().splitlines())
            )

        original = self.mod.read_text()
        self.mod.write_text("module example\n\ngo 1.28\n")
        self.assertEqual(self.script("go-version").stdout, b"1.28.2\n")
        expected(EDITORS, "true")
        expected(VERSIONS, "false", CODIUM_ARCHIVE="/nonexistent")
        self.mod.write_text(original)
        pin = "CODIUM_COMMIT=" + "f" * 40
        self.script("apply-updates", "CODIUM_VERSION=1.0.2", pin)
        self.git("commit", "-qam", "Pin VSCodium")
        expected(VERSIONS + " " + pin, "true", CODIUM_ARCHIVE="/nonexistent")

    def test_report(self):
        self.publish()

        def current():
            return self.remote("rev-parse", "compatibility")

        def last():
            return self.remote("show", "compatibility:releases.csv").splitlines()[-1]

        master = self.remote("rev-parse", "master")
        before = current()
        self.report(CODE_OUTCOME="test-fail", CODIUM_OUTCOME="pass", GH_FAIL="1")
        self.assertEqual(current(), before)
        lone = dict(RELEASE_EDITORS=EDITORS.replace("1.1.0", "1.2.0"), CODE_OUTCOME="test-fail")
        self.report(**lone)
        self.assertIn(
            "TITLE Release v1.0.0 fails with new editors", self.issues.read_text().splitlines()
        )
        self.assertIn(",fail,1.2.0,1.0.2,", last())
        before = current()
        self.assertIn("This result is already recorded.", self.report(**lone))
        self.assertEqual(
            sum(line.startswith("TITLE") for line in self.issues.read_text().splitlines()), 1
        )
        self.assertEqual(current(), before)
        for missing in ("", r"pass\n"):
            self.report(CODE_OUTCOME="pass", CODIUM_OUTCOME=missing)
            self.assertIn(",error,1.1.0,1.0.2,", last())
        before = current()
        self.report(status=0, CODE_OUTCOME="pass", CODIUM_OUTCOME="pass")
        self.assertEqual(
            self.remote("diff", "--name-only", before, "compatibility"), "releases.csv"
        )
        self.assertIn(",pass,1.1.0,1.0.2,", last())
        self.assertFalse(self.plan().stdout)
        self.assertEqual(master, self.remote("rev-parse", "master"))

    def test_unsupported(self):
        self.publish()
        self.listing.write_text('[{"version":"go1.29.0","stable":true}]')
        self.assertTrue(
            {b"release_tag=v1.0.0", b"release_go_version=unsupported"}
            <= set(self.plan().stdout.splitlines())
        )
        self.report(RELEASE_GO_VERSION="unsupported", RELEASE_EDITORS="")
        self.assertIn(
            "TITLE Release v1.0.0 uses an unsupported Go series",
            self.issues.read_text().splitlines(),
        )
        self.assertFalse(self.plan().stdout)


if __name__ == "__main__":
    unittest.main()
