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

    def test_failed_packaging_preserves_dist(self):
        dist = self.source / "dist"
        dist.mkdir()
        previous = {"install.sh": b"old installer", "SHA256SUMS": b"old sums"}
        for name, data in previous.items():
            (dist / name).write_bytes(data)

        def unchanged():
            self.assertEqual({p.name: p.read_bytes() for p in dist.iterdir()}, previous)

        for version in ("1.2.3", "v01.2.3", "v1.2.3-rc1"):
            self.assertIn(b"invalid version", build(self.source, version, self.env, reject=True))
        unchanged()

        # Use small fake binaries for failures before program inspection.
        go = self.root / "bin/go"
        shutil.copy(ROOT / "tests/fixtures/go-build-command.py", go)
        go.chmod(0o755)
        env = dict(
            self.env,
            GO_BUILD_SERIES=subprocess.check_output(
                ["bash", self.source / "scripts/go-series.sh"], text=True
            ).strip(),
            GO_BUILD_TRACE=str(self.root / "trace"),
            GO_BUILD_MARKER="test",
        )
        for path in ("src/host/future.go", "docs/tool.py", "src/container/runtime/tool.pyc"):
            with self.subTest(path=path):
                unexpected = self.source / path
                unexpected.touch()
                error = build(self.source, "v1.2.3", env, reject=True)
                self.assertIn(
                    f"unexpected release payload: {path.removeprefix('src/')}".encode(), error
                )
                unexpected.unlink()
                unchanged()

        with (self.source / "src/install.sh").open("a") as script:
            script.write('\nRELEASE_VERSION="v1.2.4"\n')
        error = build(self.source, "v1.2.3", env, reject=True)
        self.assertIn(b"release installer pin differs", error)
        unchanged()

    def test_termination_cleans_stage(self):
        # A compiler child can still create output after the packager gets SIGTERM.
        (self.source / "scripts/build-programs.sh").write_text(
            '(sleep 0.1; mkdir -p "$2") &\nkill -TERM "$PPID"\nwait\n'
        )
        self.command(sys.executable, self.source / "scripts/build-tarball.py", "v1.2.3", status=143)
        self.assertEqual(list((self.source / "dist").iterdir()), [])

    def test_artifacts(self):
        future = self.source / "src/host/future.sh"
        future.write_text("#!/bin/bash\ntrue\n")
        build(self.source, "v1.2.3", self.env)
        self.assertFalse(self.stamp.exists())
        dist = self.source / "dist"
        expected = {
            f"jailbox-{tag}-{platform}.tar.gz"
            for tag in ("v1.2.3", "latest")
            for platform in ("linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64")
        }
        self.assertEqual({p.name for p in dist.iterdir()}, expected | {"SHA256SUMS", "install.sh"})
        archive = dist / "jailbox-v1.2.3-linux-amd64.tar.gz"
        latest = dist / "jailbox-latest-linux-amd64.tar.gz"
        checksums = dist / "SHA256SUMS"
        unpack(archive, self.root)
        tree = self.root / "jailbox-v1.2.3"
        self.assertEqual(future.read_bytes(), (tree / "host/future.sh").read_bytes())
        for name in ("src", "scripts", "tests", "public-api.sh"):
            self.assertFalse((tree / name).exists())

        def update_checksums():
            with checksums.open("w") as output:
                for path in [*sorted(dist.glob("*.tar.gz")), dist / "install.sh"]:
                    print(
                        hashlib.sha256(path.read_bytes()).hexdigest(),
                        path.name,
                        sep="  ",
                        file=output,
                    )

        def validate(*, valid=False, repack=True):
            if repack:
                subprocess.run(["tar", "-czf", archive, tree.name], cwd=self.root, check=True)
                shutil.copyfile(archive, latest)
                update_checksums()
            result = self.command(
                sys.executable,
                self.source / "scripts/validate-release.py",
                "v1.2.3",
                dist,
                status=0 if valid else None,
            )
            if not valid and repack:
                self.assertTrue(result.stderr)
            return result.stderr

        for name, base in (
            ("Containerfile", "alpine:3.24"),
            ("Containerfile.template", "docker.io/library/debian:12"),
        ):
            path = tree / "libexec/images" / name
            original = path.read_text()
            self.assertIn("FROM " + base, original.splitlines())
            path.write_text(original.replace(base, "other:1"))
            self.assertIn(f"libexec/images/{name} differs".encode(), validate())
            path.write_text(original)
        wrapper = tree / "container/Containerfile.wrapper"
        wrapper.rename(self.root / "wrapper")
        self.assertIn(
            b"missing from jailbox-v1.2.3-linux-amd64.tar.gz: container/Containerfile.wrapper",
            validate(),
        )
        (self.root / "wrapper").rename(wrapper)
        build_only = tree / "container/internal"
        build_only.touch()
        self.assertIn(b"unexpected release payload: container/internal", validate())
        build_only.unlink()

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
        shutil.copyfile(tree / "libexec/linux-amd64/jailbox-container", helper)
        self.assertIn(b"invalid build settings for linux-arm64", validate())
        helper.write_bytes(original + b"LIFECYCLE_FAULT_AT")
        self.assertIn(b"includes lifecycle test hooks", validate())
        stale = original.replace(b"jailbox-build-version:1.2.3:", b"jailbox-build-version:1.2.4:")
        self.assertTrue(stale != original)
        helper.write_bytes(stale)
        self.assertIn(b"packaged program for linux-arm64 is not stamped with 1.2.3", validate())
        helper.write_bytes(original)
        validate(valid=True)
        checksums.write_text("bad\n")
        self.assertIn(b"unexpected number of release checksums", validate(repack=False))
        update_checksums()
        validate(valid=True, repack=False)
        with latest.open("ab") as stream:
            stream.write(b"different")
        self.assertIn(b"checksum mismatch", validate(repack=False))
        # Both archives have correct checksums but the alias points to different bytes.
        update_checksums()
        self.assertIn(b"latest archive differs", validate(repack=False))

        # Damage only the gzip CRC after the tar end marker. Keep both aliases and
        # the outer SHA256SUMS consistent so only gzip integrity can reject it.
        with archive.open("r+b") as stream:
            stream.seek(-8, os.SEEK_END)
            first_byte = stream.read(1)[0]
            stream.seek(-8, os.SEEK_END)
            stream.write(bytes([first_byte ^ 1]))
        shutil.copyfile(archive, latest)
        update_checksums()
        self.assertIn(b"CRC check failed", validate(repack=False))


if __name__ == "__main__":
    unittest.main()
