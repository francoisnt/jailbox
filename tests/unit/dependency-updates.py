import os
from pathlib import Path
import shutil
import sys
import tarfile
import unittest
from unittest.mock import patch
import signal
import time
import subprocess

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from update_fixture import Updates, COMMIT, PINS
from runner_log import ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from dependency_sources import newest_versions, codium_commit

DEBIAN = "BASE_IMAGE_DEBIAN=debian:13"
ALPINE = "BASE_IMAGE_ALPINE=alpine:3.25"
GO = "GO_SERIES=1.28"
CODE = "CODE_VERSION=1.1.0"
CODIUM = "CODIUM_VERSION=1.0.2"
FEDORA = "BASE_IMAGE_FEDORA=fedora:45"


class Dependencies(Updates):
    def reject(self, message, *args):
        result = self.script("apply-updates", *args, status=None)
        self.assertIn(message.encode(), result.stdout + result.stderr)

    def test_apply(self):
        for bad in (
            "",
            "debian",
            DEBIAN + ";touch x",
            "BASE_IMAGE_DEBIAN=ubuntu:24",
            "BASE_IMAGE_ALPINE=alpine:3",
            "CODIUM_VERSION=2.0.0",
            GO + ".1",
            "CODE_VERSION=$(id)",
        ):
            self.reject("Error", bad)
        self.unchanged()
        commit = "d" * 40
        self.script("apply-updates", DEBIAN, ALPINE, f"{CODIUM} CODIUM_COMMIT={commit}", CODE, GO)
        for path, line in [
            (self.pins, 'BASE_IMAGE_DEBIAN="debian:13"'),
            (self.pins, f'CODIUM_COMMIT="{commit}"   # kept comment'),
            ("src/container/tinyproxy/Containerfile", "FROM alpine:3.25"),
            ("src/host/frontend/Containerfile.template", "FROM docker.io/library/debian:13"),
            (self.mod, "go 1.28"),
            ("docs/development.md", "| Debian 13 | ✅ | ✅ |"),
        ]:
            self.assertIn(line, (self.project / path).read_text().splitlines())
        self.assertIn("golang:1.28-trixie ", (self.project / "Containerfile").read_text())
        self.script("gen-tested-matrix", "--check")

    def test_apply_all(self):
        self.mod.write_text(
            "module example\n\ngo 1.27.2 // minimum\n\nrequire example.com/lib v1.0.0\n"
        )
        self.pins.write_text(PINS + 'OTHER="keep"\n')
        self.git("commit", "-qam", "unrelated settings")
        self.script("lib/apply_updates")
        self.assertEqual(
            self.pins.read_text(),
            f'''CODIUM_VERSION="1.0.2"
CODIUM_COMMIT="{COMMIT}"   # kept comment
CODE_VERSION="1.1.0"
REMOTE_SSH_VERSION="0.1.0"
OPEN_REMOTE_SSH_VERSION="0.2.0"
BASE_IMAGE_DEBIAN="debian:13"
BASE_IMAGE_ALPINE="alpine:3.25"
BASE_IMAGE_FEDORA="fedora:45"
OTHER="keep"
''',
        )
        self.assertEqual(
            self.mod.read_text(),
            "module example\n\ngo 1.28 // minimum\n\nrequire example.com/lib v1.0.0\n",
        )
        self.assertEqual(
            (self.project / "Containerfile").read_text(),
            "FROM debian:trixie\nCOPY --from=docker.io/library/golang:1.28-trixie /usr/local/go /usr/local/go\n",
        )
        self.assertEqual(
            (self.project / "src/host/frontend/Containerfile.template").read_text(),
            "# Template\nFROM docker.io/library/debian:13\nRUN true\n",
        )
        self.assertEqual(
            (self.project / "src/container/tinyproxy/Containerfile").read_text(),
            "FROM alpine:3.25\n",
        )
        guide = (self.project / "docs/development.md").read_text()
        for text in ("| Fedora 45 |", "| Alpine 3.25 |", "VS Code 1.1.0", "VSCodium 1.0.2", COMMIT):
            self.assertIn(text, guide)
        self.script("gen-tested-matrix", "--check")
        self.script("plan-updates", "--check")
        self.assertFalse(self.script("lib/apply_updates").stdout)

    def test_failed_plan_never_applies_partial_updates(self):
        for env in (
            {"CODE_RESPONSE": "{"},
            {"CODE_RESPONSE": '{"productVersion":"1.0.0\\nGO_SERIES=1.29"}'},
            {"CODE_RESPONSE": '{"productVersion":42}'},
            {"ALPINE_MANIFEST": "ambiguous"},
            {"FAIL_URL": "library/fedora"},
            {"CODIUM_ARCHIVE": "/nonexistent"},
        ):
            with self.subTest(env=env):
                result = self.script("lib/apply_updates", status=1, **env)
                self.assertFalse(result.stdout)
                self.assertNotIn(b"pins are current", result.stderr)
                self.unchanged()

    def test_untracked_output(self):
        self.git("rm", "--cached", "docs/development.md")
        before = (self.project / "docs/development.md").read_bytes()
        self.reject("must all be tracked", DEBIAN)
        self.assertEqual((self.project / "docs/development.md").read_bytes(), before)
        self.assertEqual(self.pins.read_text(), PINS)

    def test_existing_edits(self):
        for path in (self.pins, self.project / "docs/development.md", self.mod):
            before = path.read_text()
            path.write_text(before + "# edit\n")
            self.reject("commit or stash your staged or unstaged changes", DEBIAN)
            self.assertEqual(path.read_text(), before + "# edit\n")
            path.write_text(before)
        self.pins.write_text(PINS + "# staged\n")
        self.git("add", self.pins)
        self.pins.write_text(PINS)
        self.reject("commit or stash", DEBIAN)
        self.assertIn("# staged", self.git("show", ":versions.env").splitlines())

    def test_toolchain(self):
        for version in ("go1.27.3", "go1.28.1", "go1.29.0", "default"):
            self.mod.write_text(f"module example\n\ngo 1.27\n\ntoolchain {version}\n")
            self.git("commit", "-qam", "toolchain " + version)
            self.script("apply-updates", GO)
            lines = self.mod.read_text().splitlines()
            self.assertIn("go 1.28", lines)
            self.assertEqual(
                [x for x in lines if x.startswith("toolchain")],
                [] if version == "go1.27.3" else ["toolchain " + version],
            )
            self.git("reset", "-q", "--hard", "HEAD^")

    def test_rollback(self):
        for path, contents, error, args in [
            (
                "Containerfile",
                "FROM debian:trixie\n",
                "could not find one golang image",
                [DEBIAN, GO],
            ),
            (
                "src/host/frontend/Containerfile.template",
                "# Template\nRUN true\n",
                "has no FROM line to update",
                [DEBIAN],
            ),
        ]:
            self.put(path, contents)
            self.git("commit", "-qam", "invalid template")
            self.reject(error, *args)
            self.unchanged()
            self.git("reset", "-q", "--hard", "HEAD^")

    def test_failed_verification_rolls_back_generated_files(self):
        generator = self.project / "scripts/lib/tested_matrix.py"
        with generator.open("a") as stream:
            stream.write("\ndef check(): raise ValueError('verification failed')\n")
        self.git("commit", "-qam", "fail verification")
        self.reject("the changes were undone", DEBIAN, ALPINE, GO)
        self.unchanged()

    def test_matrix_outputs(self):
        paths = self.script("gen-tested-matrix", "--outputs").stdout.decode().splitlines()
        self.assertEqual(
            paths,
            [
                "docs/development.md",
                "src/container/tinyproxy/Containerfile",
                "src/host/frontend/Containerfile.template",
            ],
        )
        self.assertEqual(
            self.script("gen-tested-matrix").stdout, (self.project / paths[0]).read_bytes()
        )
        self.pins.write_text(PINS.replace("alpine:3.24", "alpine:3.25"))
        self.put(paths[-1], "missing image\n")
        before = [(self.project / path).read_bytes() for path in paths]
        self.script("gen-tested-matrix", "--write", status=None)
        self.assertEqual(before, [(self.project / path).read_bytes() for path in paths])

    def test_interrupt(self):
        with (self.project / "scripts/lib/tested_matrix.py").open("a") as stream:
            stream.write("""
import time
def pause():
    Path(os.environ["GENERATOR_STARTED"]).touch()
    while not Path(os.environ["GENERATOR_RELEASE"]).exists():
        time.sleep(0.1)
if os.environ["PAUSE_AT"] == "--write":
    write = pause
else:
    check = pause
""")
        self.git("commit", "-qam", "wait during regeneration")
        self.env["REAL_GIT"] = shutil.which("git")
        self.install("git", "dependency-updates.py")
        for sig, stage in (
            (signal.SIGINT, "--write"),
            (signal.SIGTERM, "--write"),
            (signal.SIGHUP, "--write"),
            (signal.SIGINT, "--check"),
        ):
            started = self.root / f"started-{sig}{stage}"
            release = self.root / f"release-{sig}{stage}"
            env = dict(
                self.env,
                GENERATOR_STARTED=str(started),
                GENERATOR_RELEASE=str(release),
                PAUSE_AT=stage,
            )
            if stage == "--check":
                # Interrupt after the generator wrote its outputs, then again during rollback.
                env["INTERRUPT_CHECKOUT"] = "1"
            with subprocess.Popen(
                [sys.executable, "scripts/apply-updates.py", DEBIAN],
                cwd=self.project,
                env=env,
                start_new_session=True,
                stdout=subprocess.PIPE,
                stderr=subprocess.STDOUT,
            ) as process:
                try:
                    deadline = time.monotonic() + 30
                    while not started.exists():
                        self.assertIsNone(process.poll())
                        self.assertLess(time.monotonic(), deadline)
                        time.sleep(0.05)
                    self.assertIn(
                        'BASE_IMAGE_DEBIAN="debian:13"', self.pins.read_text().splitlines()
                    )
                    process.send_signal(sig)
                finally:
                    release.touch()
                    out, _ = process.communicate(timeout=30)
                if stage == "--check":
                    self.assertIn(b"interrupting checkout", out)
                self.assertEqual(process.returncode, 128 + sig)
                self.assertIn(b"the changes were undone", out)
            self.unchanged()

    def test_stale(self):
        self.pins.write_text(PINS.replace("alpine:3.24", "alpine:3.25"))
        result = self.script("gen-tested-matrix", "--check", status=None)
        self.assertIn(
            b"src/container/tinyproxy/Containerfile FROM (alpine:3.24)",
            result.stdout + result.stderr,
        )

    def test_versions(self):
        log = self.root / "lookups"
        with patch.dict(
            os.environ,
            self.env,
            GO_RELEASE_LISTING="",
            GO_LISTING_FIXTURE=str(self.listing),
            GO_LOOKUP_LOG=str(log),
        ):
            versions = newest_versions()
            self.assertEqual(codium_commit("1.0.2"), COMMIT)
        self.assertEqual(len(log.read_text().splitlines()), 1)
        self.assertEqual(
            {
                CODIUM,
                CODE,
                "REMOTE_SSH_VERSION=0.1.0",
                "OPEN_REMOTE_SSH_VERSION=0.2.0",
                DEBIAN,
                ALPINE,
                FEDORA,
                GO,
            },
            {f"{key}={value}" for key, value in versions.items()},
        )
        for env, message in (
            (dict(ALPINE_MANIFEST="ambiguous"), b"numbered stable alpine image"),
            (dict(FAIL_URL="open-vsx"), b"Open VSX"),
            (dict(GO_RELEASE_LISTING="/nonexistent"), b"Go series"),
            (dict(FAIL_URL="library/fedora"), b"fedora image manifest"),
            (dict(FAIL_URL="releases/download"), b"download the VSCodium 1.0.2 package"),
        ):
            result = self.script("plan-updates", status=1, **env)
            self.assertFalse(result.stdout)
            self.assertIn(b"Error:", result.stderr)
            self.assertIn(message, result.stderr)
            self.assertNotIn(b"Command [", result.stderr)
        self.listing.write_text(
            '[{"version":"go1.29.0","stable":true},{"version":"go1.28.2","stable":true}]'
        )
        self.assertIn(b"no longer supported", self.script("go-version", status=1).stderr)
        self.script("go-version", GO_RELEASE_LISTING="/nonexistent", status=1)
        self.archive("unknown")
        with patch.dict(os.environ, self.env), self.assertRaisesRegex(ValueError, "CODIUM_COMMIT"):
            codium_commit("1.0.2")

    def test_codium_package(self):
        archive = Path(self.env["CODIUM_ARCHIVE"])
        archive.write_bytes(b"not a tarball")
        downloads = self.root / "downloads"
        downloads.mkdir()
        result = self.script("plan-updates", status=1, TMPDIR=str(downloads))
        self.assertEqual(list(downloads.iterdir()), [])
        self.assertFalse(result.stdout)
        self.assertIn(b"Error: could not read the VSCodium 1.0.2 package", result.stderr)
        self.assertNotIn(b"Traceback", result.stderr)
        product = self.root / "product.json"
        for count in (0, 2):
            with tarfile.open(archive, "w:gz") as package:
                for _ in range(count):
                    package.add(product, "resources/app/product.json")
            with (
                patch.dict(os.environ, self.env),
                self.assertRaisesRegex(ValueError, "no single product.json"),
            ):
                codium_commit("1.0.2")

    def test_plan(self):
        base = self.git("rev-parse", "HEAD")
        lines = [CODE, f"{CODIUM} CODIUM_COMMIT={COMMIT}", DEBIAN, ALPINE, FEDORA, GO]
        self.assertEqual(self.script("plan-updates").stdout.decode(), "\n".join(lines) + "\n")
        self.unchanged()
        self.assertEqual(self.git("rev-parse", "HEAD"), base)

        def check(**env):
            return self.script("plan-updates", "--check", status=None, **env).stderr.decode()

        missing = {"CODIUM_ARCHIVE": "/nonexistent"}
        errors = check(**missing).splitlines()
        self.assertIn("Release requires updated dependency pins. Available updates:", errors)
        for line in lines:
            self.assertIn(line.split()[0], errors)
        self.assertIn(
            "Could not verify that all dependency pins are current.", check(FAIL_URL="open-vsx")
        )
        self.assertFalse(self.script("plan-updates", status=None, **missing).stdout)
        self.unchanged()
        for line in lines:
            self.script("apply-updates", *line.split())
            self.git("commit", "-qam", "Apply " + line)
        self.assertFalse(self.script("plan-updates", **missing).stdout)
        self.script("plan-updates", "--check")
        self.assertIn("Could not verify the VSCodium build commit for 1.0.2.", check(**missing))
        pins = self.pins.read_text()
        for bad in ("invalid-commit", COMMIT + " " + GO, "d" * 40):
            self.pins.write_text(pins.replace(COMMIT, bad))
            self.assertIn("CODIUM_COMMIT", check())
        self.pins.write_text(pins)
        self.unchanged()

    def test_rules(self):
        self.command(sys.executable, ROOT / "tests/lib/test-dependency-updates.py")


if __name__ == "__main__":
    unittest.main()
