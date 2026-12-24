from pathlib import Path
import sys
import unittest
import hashlib
import os
import re
import shutil
import subprocess

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from distribution import ROOT, build, source_tree, unpack
from cli_case import Project


class Versions(Project):
    def setUp(self):
        super().setUp()
        self.source = source_tree(self.root / "source")
        self.core = self.source / "src/jailcore"
        self.stamp = self.source / "src/VERSION"
        (self.project / "jailbox.conf").write_text(
            "invalid configuration $(touch should-not-exist)\n"
        )
        tools = self.root / "bin"
        tools.mkdir()
        podman = tools / "podman"
        podman.write_text("#!/bin/sh\necho 'Podman must not be called' >&2\nexit 99\n")
        podman.chmod(0o755)
        self.env.update(PATH=f"{tools}:{os.environ['PATH']}", JAILBOX_CONFIG_UNDECLARED="invalid")

    def test_checkout(self):
        dev = self.launch("--version")
        self.assertEqual(dev.stdout, b"jailbox dev\n")
        self.assertFalse(dev.stderr or (self.project / "should-not-exist").exists())
        self.assertFalse(self.launch("--version", "extra", status=None).stdout)

        def invalid():
            result = self.launch("--version", status=None)
            self.assertFalse(result.stdout)
            self.assertTrue(result.stderr)

        for value in (
            b"",
            b"garbage",
            b"1.2.3",
            b"1.2.3\n\n",
            b"01.2.3\n",
            b"1.2.3\r\n",
            b"1.2.3\nother\n",
            b"1.2.3\0\n",
            b"1.2.3\n",
        ):
            with self.subTest(value=value):
                self.stamp.write_bytes(value)
                invalid()
        self.assertIn(
            b"existing VERSION stamp", build(self.source, "v1.2.4", self.env, reject=True)
        )
        self.stamp.unlink()
        self.stamp.symlink_to("/missing-stamp")
        invalid()
        build(self.source, "v1.2.4", self.env, reject=True)

    def test_artifacts(self):
        future = self.source / "src/host/future.sh"
        future.write_text("#!/bin/bash\ntrue\n")
        build(self.source, "v1.2.3", self.env)
        self.assertFalse(self.stamp.exists())
        dist = self.source / "dist"
        archive = dist / "jailbox-v1.2.3-linux-amd64.tar.gz"
        latest = dist / "jailbox-latest-linux-amd64.tar.gz"
        checksums = dist / "SHA256SUMS"
        unpack(archive, self.root)
        tree = self.root / "jailbox-v1.2.3"
        self.assertEqual(future.read_bytes(), (tree / "host/future.sh").read_bytes())
        for name in ("src", "scripts", "tests", "public-api.sh"):
            self.assertFalse((tree / name).exists())

        def validate(*, valid=False, repack=True):
            if repack:
                subprocess.run(["tar", "-czf", archive, tree.name], cwd=self.root, check=True)
                shutil.copyfile(archive, latest)
                with checksums.open("w") as output:
                    for path in [*sorted(dist.glob("*.tar.gz")), dist / "install.sh"]:
                        digest = hashlib.sha256()
                        with path.open("rb") as stream:
                            for chunk in iter(lambda: stream.read(1024 * 1024), b""):
                                digest.update(chunk)
                        print(digest.hexdigest(), path.name, sep="  ", file=output)
            result = self.command(
                "bash",
                ROOT / "scripts/validate-release.sh",
                "v1.2.3",
                dist,
                status=0 if valid else None,
            )
            if not valid and repack:
                self.assertTrue(result.stderr)
            return result.stderr

        stamp = tree / "VERSION"
        stamp.unlink()
        validate()
        for value in ("malformed", "1.2.4"):
            stamp.write_text(value + "\n")
            validate()
        stamp.write_text("1.2.3\n")
        (tree / "jailbox").unlink()
        validate()
        (tree / "jailbox").symlink_to("libexec/jailbox")
        core = tree / "jailcore"
        core.chmod(0o644)
        validate()
        core.chmod(0o755)
        frontend = tree / "libexec/jailbox"
        saved = self.root / "frontend"
        frontend.rename(saved)
        shutil.copy(tree / "libexec/jailbox-core", frontend)
        validate()
        saved.replace(frontend)
        core.unlink()
        core.symlink_to("libexec/jailbox")
        validate()
        core.unlink()
        core.symlink_to("libexec/jailbox-core")
        validate(valid=True)
        installer = dist / "install.sh"
        original = installer.read_bytes()
        installer.write_bytes(original + b"\n# different standalone installer\n")
        validate()
        for pin in ("", "v1.2.4"):
            installer.write_bytes(
                re.sub(rb"(?m)^RELEASE_VERSION=.*$", f'RELEASE_VERSION="{pin}"'.encode(), original)
            )
            shutil.copy(installer, tree / "install.sh")
            self.assertIn(b"release installer pin differs", validate())
        installer.write_bytes(original)
        shutil.copy(installer, tree / "install.sh")
        validate(valid=True)
        helper = tree / "libexec/linux-arm64/jailbox-container"
        original = helper.read_bytes()
        helper.write_bytes(original + b"LIFECYCLE_FAULT_AT")
        self.assertIn(b"includes lifecycle test hooks", validate())
        stale = original.replace(b"jailbox-build-version:1.2.3:", b"jailbox-build-version:1.2.4:")
        self.assertTrue(stale != original)
        helper.write_bytes(stale)
        self.assertIn(b"packaged program for linux-arm64 is not stamped with 1.2.3", validate())
        helper.write_bytes(original)
        validate(valid=True)
        checksums.write_text("bad\n")
        validate(repack=False)
        validate(valid=True)
        with latest.open("ab") as stream:
            stream.write(b"different")
        validate(repack=False)


if __name__ == "__main__":
    unittest.main()
