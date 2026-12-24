from pathlib import Path
import sys
import unittest
import signal
import time
import subprocess

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from update_fixture import Updates, COMMIT, PINS
from runner_log import ROOT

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
            ("Containerfile", "FROM debian:trixie\n", "the changes were undone", [DEBIAN, GO]),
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

    def test_interrupt(self):
        script = self.project / "scripts/gen-tested-matrix.sh"
        script.rename(script.with_name("real.sh"))
        script.write_text("""#!/bin/bash
set -euo pipefail
if [[ $1 == --write ]]; then
    touch "$GENERATOR_STARTED"
    while [[ ! -e "$GENERATOR_RELEASE" ]]; do sleep 0.1; done
fi
exec bash "$(dirname "$0")/real.sh" "$@"
""")
        self.git("add", "scripts")
        self.git("commit", "-qm", "wait during regeneration")
        for sig in (signal.SIGTERM, signal.SIGHUP):
            started = self.root / f"started-{sig}"
            release = self.root / f"release-{sig}"
            env = dict(self.env, GENERATOR_STARTED=str(started), GENERATOR_RELEASE=str(release))
            with subprocess.Popen(
                ["bash", "scripts/apply-updates.sh", DEBIAN],
                cwd=self.project,
                env=env,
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
                self.assertNotEqual(process.returncode, 0)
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
        result = self.script(
            "resolve-updates",
            GO_RELEASE_LISTING="",
            GO_LISTING_FIXTURE=str(self.listing),
            GO_LOOKUP_LOG=str(log),
        )
        self.assertEqual(len(log.read_text().splitlines()), 1)
        self.assertTrue(
            {
                CODIUM,
                CODE,
                "REMOTE_SSH_VERSION=0.1.0",
                "OPEN_REMOTE_SSH_VERSION=0.2.0",
                DEBIAN,
                ALPINE,
                FEDORA,
                GO,
            }
            <= set(result.stdout.decode().splitlines())
        )
        for env in (
            dict(ALPINE_MANIFEST="ambiguous"),
            dict(FAIL_URL="open-vsx"),
            dict(GO_RELEASE_LISTING="/nonexistent"),
        ):
            self.assertFalse(self.script("resolve-updates", status=None, **env).stdout)
        self.listing.write_text(
            '[{"version":"go1.29.0","stable":true},{"version":"go1.28.2","stable":true}]'
        )
        self.script("go-version", status=3)
        self.script("go-version", GO_RELEASE_LISTING="/nonexistent", status=1)
        self.assertEqual(
            self.script("resolve-codium-commit", "1.0.2").stdout.decode().strip(), COMMIT
        )
        self.archive("unknown")
        self.script("resolve-codium-commit", "1.0.2", status=None)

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
