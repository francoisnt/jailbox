from pathlib import Path
import sys
import unittest
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from tool_case import Tools, ROOT


class Release(Tools):
    def setUp(self):
        super().setUp()
        for key in ("GITHUB_OUTPUT", "RELEASE_BRANCH", "REQUEST_TAG", "FIRST_MAJOR", "BUMP"):
            self.env.pop(key, None)
        self.copy(
            "scripts/release.py",
            "scripts/select_release_request.py",
            "scripts/go-series.sh",
            "go.mod",
        )
        series = self.command("bash", "scripts/go-series.sh").stdout.decode().strip()
        self.go = series + ".3"
        self.assessed = ["--assessed-go-version", self.go]
        self.env.update(RESOLVED_GO_VERSION=self.go, ASSESSED_GO_VERSION=self.go)
        for folder in ("scripts/lib", "internal/configapi", "internal/cmd/apidiff"):
            shutil.copytree(
                ROOT / folder, self.project / folder, ignore=shutil.ignore_patterns("__pycache__")
            )
        self.api = self.project / "internal/configapi/api.go"
        self.git("init", "-q", "-b", "master")
        self.git("add", "scripts", "go.mod", "internal")
        self.git("commit", "-qm", "baseline")

    def version(self, expected, *args):
        result = self.script("release", "--print-version", *args, status=0 if expected else None)
        if expected:
            self.assertEqual(result.stdout.decode().strip(), expected)
        else:
            self.assertFalse(result.stdout)
            self.assertTrue(result.stderr)
        return result.stderr

    def test_bumps(self):
        self.assertIn(
            b"Use --yes to skip the bump prompt for unattended previews",
            self.script("release", "--help").stdout,
        )
        self.version("v0.1.0")
        self.version("v1.0.0", "--bump", "major")
        self.version("v1.0.0", "--first-major")
        self.git("tag", "v0.8.2")
        self.version("v0.8.3", "--yes")
        for args in (
            "--bump invalid",
            "--bump patch --bump major",
            "--bump",
            "--bump minor --first-major",
            "--first-major --bump major",
        ):
            self.version(None, *args.split())
        baseline = self.api.read_text()
        added = "".join(
            line + ('    {"ADDED", "scalar", "machine", ""},\n' if '{"DEV_IMAGE",' in line else "")
            for line in baseline.splitlines(True)
        )
        removed = "".join(line for line in added.splitlines(True) if '{"DEV_IMAGE",' not in line)

        def commit(contents):
            self.api.write_text(contents)
            self.git("commit", "-qam", "Change public keys")

        for tag, patch, minor, major in [
            ("v0.8.2", "v0.8.3", "v0.9.0", "v1.0.0"),
            ("v1.2.3", "v1.2.4", "v1.3.0", "v2.0.0"),
        ]:
            stable = tag == "v1.2.3"
            if stable:
                self.git("tag", tag)
                self.version(None, "--first-major")
            self.version(patch)
            for level, expected in [("minor", minor), ("major", major), ("patch", patch)]:
                self.version(expected, "--bump", level)
            commit(added)
            self.version(minor if stable else patch, "--bump", "patch")
            commit(removed)
            self.version(major if stable else minor, "--bump", "minor")
            if not stable:
                self.version(minor, "--bump", "patch")
                commit(baseline)

    def test_requests(self):
        self.publish_fixture("v0.8.2")

        def select(expected, **env):
            result = self.script("select_release_request", status=0 if expected else None, **env)
            self.assertEqual(result.stdout.decode().strip(), expected or "")
            if not expected:
                self.assertTrue(result.stderr)

        def pushed(expected, *args):
            self.script("release", "--yes", *self.assessed, *args)
            self.git("fetch", "--tags", "origin")
            (tag,) = self.git("tag", "--list", "release-request-*").splitlines()
            select(expected, RELEASE_EVENT="push", REQUEST_TAG=tag, ASSESSED_GO_VERSION="")
            self.git("tag", "-d", tag)
            self.git("push", "origin", ":refs/tags/" + tag)

        for level, expected in [("patch", "v0.8.3"), ("minor", "v0.9.0"), ("major", "v1.0.0")]:
            pushed(expected, "--bump", level)
            select(expected, RELEASE_EVENT="workflow_dispatch", FIRST_MAJOR="false", BUMP=level)
        pushed("v0.8.3")
        select(None, RELEASE_EVENT="push", REQUEST_TAG="release-request")
        pushed("v1.0.0", "--first-major")
        select(None, RELEASE_EVENT="push", REQUEST_TAG="v9.9.9")
        for bump in ("minor", "major"):
            select(None, RELEASE_EVENT="workflow_dispatch", FIRST_MAJOR="true", BUMP=bump)
        select(None, RELEASE_EVENT="workflow_dispatch", BUMP="invalid")
        select("v0.8.3", RELEASE_EVENT="workflow_dispatch", BUMP="auto")

    def test_assessed_go_version(self):
        self.publish_fixture()
        for args in ([], ["--assessed-go-version", "invalid"]):
            self.script("release", "--yes", *args, status=None)
        self.assertFalse(self.git("ls-remote", "--refs", "origin", "refs/tags/release-request-*"))
        target = self.git("rev-parse", "HEAD")
        for assessed in ("", "invalid", self.go + "0", self.go):
            with self.subTest(assessed=assessed):
                message = f"jailbox release request v2\nv1.2.3\n{target}\n{target}\n{assessed}\n\n"
                self.git("tag", "-fa", "fixture", "--cleanup=verbatim", "-m", message)
                oid = self.git("rev-parse", "fixture")
                tag = "release-request-" + oid
                self.git("update-ref", "refs/tags/" + tag, oid)
                for event in ("workflow_dispatch", "push"):
                    output = self.root / f"{event}-{assessed}"
                    self.script(
                        "select_release_request",
                        RELEASE_EVENT=event,
                        REQUEST_TAG=tag if event == "push" else "",
                        ASSESSED_GO_VERSION=assessed if event == "workflow_dispatch" else self.go,
                        GITHUB_OUTPUT=str(output),
                        status=0 if assessed == self.go else None,
                    )
                    self.assertEqual(output.exists(), assessed == self.go)

    def publish_fixture(self, version="v1.2.3"):
        self.git("tag", version)
        self.git("init", "--bare", "-q", "-b", "master", self.root / "origin")
        self.git("remote", "add", "origin", self.root / "origin")
        self.git("push", "-qu", "--tags", "origin", "master")
        (self.bin / "codex").symlink_to(shutil.which("false"))
        self.env.update(PATH=self.path, RELEASE_BRANCH="master")

    def test_prompt(self):
        self.publish_fixture()
        result = self.command(
            sys.executable,
            "scripts/release.py",
            *self.assessed,
            "--bump",
            "minor",
            data=b"major\ny\n",
        )
        for text in (
            b"Automatic bump: patch.",
            b"Requested minimum bump: minor.",
            b"Selected version after applying the minimum: v1.3.0.",
            b"Selected version: v2.0.0",
        ):
            self.assertIn(text, result.stdout)
        self.script("release", "--yes", *self.assessed)
        requests = self.git(
            "ls-remote", "--refs", "origin", "refs/tags/release-request-*"
        ).splitlines()
        self.assertEqual(len(requests), 2)
        for suffix in ("-bump-major", ""):
            self.assertRegex(
                "\n".join(requests),
                rf"(?m)^([0-9a-f]{{40}})\trefs/tags/release-request{suffix}-\1$",
            )
        for request in requests:
            tag = request.split("/")[-1]
            self.script(
                "select_release_request", "--cleanup", RELEASE_EVENT="push", REQUEST_TAG=tag
            )
        self.assertFalse(self.git("ls-remote", "--refs", "origin", "refs/tags/release-request-*"))

    def test_default_branch(self):
        self.publish_fixture()

        def check(event, ref, status=0):
            self.script(
                "select_release_request",
                "--check-branch",
                DEFAULT_BRANCH="master",
                GITHUB_EVENT_NAME=event,
                GITHUB_REF=ref,
                status=status,
            )

        check("workflow_dispatch", "refs/heads/dev", None)
        check("workflow_dispatch", "refs/heads/master")
        check("push", "refs/tags/release-request")
        self.git("commit", "--allow-empty", "-qm", "ahead")
        check("push", "refs/tags/release-request", None)
        self.script("release", "--yes", *self.assessed, status=None)

    def test_invalid(self):
        for tag in ("v09.2.3", "v9.02.3", "v9.2.03"):
            self.git("tag", tag)
            self.assertIn(f"invalid version '{tag}'".encode(), self.version(None))
            self.version(None, "--bump", "major")
            self.git("tag", "-d", tag)

    def test_failed_inspections(self):
        self.publish_fixture()
        wrapper = self.install("git", "release/fail_git.py")
        for partial in ("", "v0.8.2"):
            for operation in ("status", "tag", "ls-remote", "rev-parse", "selected"):
                result = self.script(
                    "release",
                    "--yes",
                    *self.assessed,
                    "--bump",
                    "minor",
                    status=None,
                    REAL_GIT=shutil.which("git"),
                    FAIL_GIT=operation,
                    PARTIAL=partial,
                )
                self.assertFalse(result.stdout)
                self.assertTrue(result.stderr)
        wrapper.unlink()
        self.assertFalse(self.git("ls-remote", "--refs", "origin", "refs/tags/release-request-*"))


if __name__ == "__main__":
    unittest.main()
