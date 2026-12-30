from pathlib import Path
import sys
import unittest
import os
import re
import shutil
import subprocess
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from distribution import ROOT, platform, source_tree, installation, build, unpack

MASKS = (0o022, 0o002)
ASSETS = "https://github.com/francoisnt/jailbox/releases/download"
FIXTURES = ROOT / "tests/fixtures"


class Bundle(unittest.TestCase):
    def install(self, script=None, *, fail=None, data=None, cwd=None, mask=-1, **changes):
        args = [self.bash]
        if script is not None:
            args.append(script)
        result = subprocess.run(
            args,
            cwd=cwd or self.root,
            input=data,
            env=self.env | changes,
            umask=mask,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
        )
        text = result.stdout.decode(errors="replace")
        if fail:
            self.assertNotEqual(result.returncode, 0, text)
            self.assertIn(fail, text)
        else:
            self.assertEqual(result.returncode, 0, text)
        return text

    def version(self, expected="9.8.7"):
        self.assertEqual(
            subprocess.check_output([self.bin / "jailbox", "--version"], text=True).strip(),
            f"jailbox {expected}",
        )

    def tools(self, name, **sources):
        folder = self.root / name
        folder.mkdir(exist_ok=True)
        for tool, source in sources.items():
            path = folder / tool
            if isinstance(source, Path):
                shutil.copy(source, path)
            else:
                path.write_text("#!/bin/sh\n" + source + "\n")
            path.chmod(0o755)
        return f"{folder}:{self.env['PATH']}"

    def docs(self, base):
        subprocess.run(["diff", "-r", self.source / "docs", base / "docs"], check=True)
        self.assertEqual((ROOT / "LICENSE").read_bytes(), (base / "LICENSE").read_bytes())
        for name in ("ARCHITECTURE.md", "CONTRIBUTING.md"):
            self.assertFalse((base / name).exists())

    def test_bundle(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.source = source_tree(self.root / "source")
        nested = self.source / "docs/extra/guide.md"
        nested.parent.mkdir()
        nested.write_text("Extra documentation\n")
        self.checkout = self.source / "install.sh"
        self.bin = self.root / "bin"
        self.target = self.root / "share/jailbox"
        self.env = installation(self.root)
        self.bash = "/bin/bash" if sys.platform == "darwin" else "bash"
        self.dist = self.source / "dist"
        file = self.source / "cmd/jailcore/Containerfile.wrapper"
        # A clean checkout cannot silently compile an incomplete host command.
        for command in ("jailbox", "jailcore"):
            missing = subprocess.run(
                ["go", "build", "-mod=readonly", "-o", self.root / command, f"./cmd/{command}"],
                cwd=self.source,
                capture_output=True,
            )
            self.assertNotEqual(missing.returncode, 0, missing)
            self.assertIn(b"_assets/", missing.stderr)
        # A release must ignore stale checkout preparation and leave it alone.
        stale = self.source / "cmd/jailcore/internal/resources/_assets/linux-arm64"
        stale.parent.mkdir()
        stale.write_bytes(b"stale helper")
        build(self.source, "v9.8.7")
        self.assertEqual(stale.read_bytes(), b"stale helper")
        unpack(self.dist / f"jailbox-v9.8.7-{platform()}.tar.gz", self.root)
        self.bundle = self.root / "jailbox-v9.8.7"
        self.installer = self.bundle / "install.sh"
        self.docs(self.bundle)
        self.assertIn(file.read_bytes(), (self.bundle / "jailcore").read_bytes())
        self.assertNotRegex(
            (self.bundle / "README.md").read_text(), r"ARCHITECTURE\.md|CONTRIBUTING\.md"
        )
        subprocess.run([sys.executable, ROOT / "scripts/lib/public_api.py", "--check"], check=True)
        help_text = subprocess.check_output([ROOT / "bin/jailbox", "--help"])
        self.assertRegex(
            help_text,
            b"reset .*Save needed home files first.*permanently delete all home contents.*sandbox Git clone",
        )
        self.assertRegex(help_text, b"init .*starter Containerfile")
        self.assertRegex(
            help_text,
            b"--clean .*Save work first.*home.*runtime state.*sandbox Git clone.*uncommitted work.*unpublished commits",
        )
        core = self.bundle / "jailcore"
        core.rename(self.root / "saved-core")
        self.install(self.installer, fail="missing jailbox program jailcore")
        self.assertFalse(self.target.parent.exists() or self.bin.exists())
        (self.root / "saved-core").rename(core)
        for mask in MASKS:
            self.install(self.installer, mask=mask)
            self.assertEqual(
                os.readlink(self.bin / "git-remote-jailbox"),
                str(self.target / "jailcore"),
            )
            core = self.bin / "jailcore"
            for name in ("jailbox", "jailcore"):
                self.assertEqual(os.readlink(self.bin / name), str(self.target / name))
                self.assertFalse((self.target / name).is_symlink())
            schema = subprocess.check_output([core, "config-schema"])
            frontend = self.target / "jailbox"
            frontend.rename(self.root / "frontend")
            self.assertEqual(schema, subprocess.check_output([core, "config-schema"]))
            (self.root / "frontend").rename(frontend)
            for name in ("jailcore", "jailbox", "README.md"):
                self.assertEqual(
                    (self.bundle / name).read_bytes(), (self.target / name).read_bytes()
                )
            self.docs(self.target)
            self.assertEqual(help_text, subprocess.check_output([self.bin / "jailbox", "--help"]))
            project = self.root / f"project-{mask}"
            project.mkdir()
            subprocess.run([self.bin / "jailbox", "init"], cwd=project, umask=mask, check=True)
            self.assertIn(
                "FROM docker.io/library/debian:12",
                (project / "Containerfile").read_text().splitlines(),
            )
            self.assertEqual(
                (project / "jailbox.conf").read_bytes(),
                (ROOT / "cmd/jailbox/jailbox.conf.template").read_bytes(),
            )
        subprocess.run(
            [sys.executable, ROOT / "tests/lib/image_guide.py", ROOT, self.target], check=True
        )
        self.rebuild(file)
        self.downloads()
        self.rollback()

    def rebuild(self, file):
        output = self.source / "bin"
        self.assertFalse(output.exists())
        for body in ("cat", r'printf "a\0b\0"; exit 42'):
            path = self.tools("build-tools", sort=body)
            self.assertIn("PATH", self.install(self.checkout, PATH=path, fail="sort -z"))
            self.version()
            self.assertFalse(output.exists())
            self.assertTrue(
                (self.bundle / "jailcore").read_bytes() == (self.bin / "jailcore").read_bytes()
            )
        (self.root / "build-tools/sort").unlink()
        path = self.tools("build-tools", podman=FIXTURES / "go_build_podman.py")
        self.tools("failing", go="exit 42")
        failed = f"{self.root}/failing:{path}"
        self.install(self.checkout, PATH=failed, fail="could not build the checkout programs")
        self.version()
        self.assertFalse((output / "jailcore").exists())
        self.install(self.checkout, PATH=path, SHELL="/bin/bash")
        for name in ("jailcore", "jailbox"):
            self.assertTrue(os.access(self.target / name, os.X_OK))
        self.assertFalse((self.target / "cmd").exists())
        self.assertTrue((output / ".build-fingerprint").is_file())
        self.assertFalse((self.target / ".build-fingerprint").exists())
        (output / "stale").touch()
        original = file.read_bytes()
        file.write_text("changed runtime dependency\n")
        self.install(self.checkout, PATH=failed, fail="could not build the checkout programs")
        self.assertIn(original, (self.target / "jailcore").read_bytes())
        file.write_bytes(original)
        text = self.install(self.checkout, PATH=failed, SHELL="/bin/bash")
        self.assertIn("Checkout programs are up to date.", text)
        self.assertIn(f"Note: {self.bin} is not in PATH.", text)
        self.assertIn("git-remote-jailbox", text)
        (line,) = re.findall(r"(?m)^  (export PATH=.*)$", text)
        resolved = subprocess.check_output(
            ["bash", "-c", line + "\ntype -P git-remote-jailbox"], text=True
        )
        self.assertEqual(resolved.strip(), str(self.bin / "git-remote-jailbox"))
        self.assertIn(
            f"add this line to {Path.home()}/.zshrc",
            self.install(self.checkout, SHELL="/usr/bin/zsh"),
        )
        fish = self.install(self.checkout, SHELL="/usr/bin/fish")
        self.assertIn(f"  fish_add_path {self.bin}", fish)
        self.assertNotIn("export PATH=", fish)
        nu = self.install(self.checkout, SHELL="/usr/bin/nu")
        self.assertIn(f"Add {self.bin} to PATH using your shell's configuration", nu)
        self.assertNotRegex(nu, "export PATH=|fish_add_path")
        self.assertNotIn(
            "not in PATH", self.install(self.checkout, PATH=f"{self.bin}:{self.env['PATH']}")
        )
        self.assertFalse((self.target / "native").exists())
        self.assertFalse((self.target / "stale").exists())
        self.docs(self.target)

    def downloads(self):
        old = self.root / "older-release"
        shutil.copytree(self.dist, old)
        requests = self.root / "requests"
        path = self.tools("downloads", curl=FIXTURES / "release-installer/curl.py")
        self.env.pop("JAILBOX_RELEASE_BASE_URL", None)
        self.env.update(
            INSTALLER_PINNED_ASSETS=str(old),
            INSTALLER_ASSETS=str(self.dist),
            INSTALLER_REQUESTS=str(requests),
        )
        build(self.source, "v9.8.8")
        self.assertIn('RELEASE_VERSION=""', self.checkout.read_text().splitlines())
        pinned = (old / "install.sh").read_bytes()
        latest = (self.dist / "install.sh").read_bytes()
        self.assertEqual(self.installer.read_bytes(), pinned)
        asset = f"jailbox-latest-{platform()}.tar.gz"

        def download(version, **options):
            requests.write_bytes(b"")
            self.install(PATH=path, **options)
            self.version(version)
            self.assertEqual(
                requests.read_text().splitlines(),
                [f"{ASSETS}/v{version}/{name}" for name in (asset, "SHA256SUMS")],
            )

        for mask in MASKS:
            download("9.8.7", data=pinned, mask=mask, cwd=self.source)
            self.assertEqual(pinned, (self.target / "install.sh").read_bytes())
            self.docs(self.target)
        download("9.8.8", data=latest)
        saved = self.root / "saved-project"
        (saved / "container").mkdir(parents=True)
        (saved / "host").mkdir()
        (saved / "VERSION").write_text("9.8.7\n")
        (saved / "install.sh").write_bytes(latest)
        download("9.8.8", script="install.sh", cwd=saved)
        with (self.dist / asset).open("ab") as stream:
            stream.write(b"corrupt\n")
        self.install(data=latest, PATH=path, fail=f"checksum verification failed for {asset}")
        self.version("9.8.8")
        download("9.8.7", data=latest, JAILBOX_RELEASE_BASE_URL=ASSETS + "/v9.8.7")
        self.tools("downloads", uname=FIXTURES / "release-installer/fault.py")
        # Stop at the first download so foreign executables never run.
        for system, arch, expected in (
            ("Linux", "x86_64", "linux-amd64"),
            ("Linux", "aarch64", "linux-arm64"),
            ("Darwin", "x86_64", "darwin-amd64"),
            ("Darwin", "arm64", "darwin-arm64"),
        ):
            requests.write_bytes(b"")
            self.install(
                data=pinned,
                PATH=path,
                TEST_OS=system,
                TEST_ARCH=arch,
                INSTALLER_PINNED_ASSETS=str(self.root / "missing"),
                fail="Downloading jailbox",
            )
            self.assertEqual(
                requests.read_text().splitlines(),
                [f"{ASSETS}/v9.8.7/jailbox-latest-{expected}.tar.gz"],
                "install.sh selected the wrong release platform",
            )
        for system, arch in (("FreeBSD", "x86_64"), ("Linux", "riscv64")):
            requests.write_bytes(b"")
            self.install(
                data=pinned, PATH=path, TEST_OS=system, TEST_ARCH=arch, fail="unsupported host"
            )
            self.assertFalse(requests.read_bytes())
            self.version()

    def rollback(self):
        self.install(self.installer)
        keep = self.target / "preserved"
        keep.write_text("keep\n")

        def preserved():
            self.assertEqual(keep.read_text(), "keep\n")
            self.assertFalse((self.target / "partial").exists())
            self.version()
            self.assertFalse(list(self.target.parent.glob(".jailbox.install.*")))

        fault = FIXTURES / "release-installer/fault.py"
        self.install(
            self.installer,
            PATH=self.tools("copy", cp=fault),
            fail="could not copy installer bundle",
        )
        preserved()
        path = self.tools("publish", mv=fault, ln=fault)
        for mask in MASKS:
            self.install(
                self.checkout, PATH=path, mask=mask, fail="could not publish the installation"
            )
            preserved()
        (self.root / "publish/mv").unlink()
        alternate = self.root / "alternate-bin"
        for mask in MASKS:
            self.install(
                self.checkout,
                PATH=path,
                mask=mask,
                JAILBOX_BIN_DIR=str(alternate),
                fail="could not publish the jailbox command",
            )
            for name in ("jailbox", "jailcore", "git-remote-jailbox"):
                self.assertFalse(os.path.lexists(alternate / name))
            preserved()
        helper = alternate / "git-remote-jailbox"
        helper.symlink_to(self.root / "user-owned-helper")
        self.install(
            self.checkout,
            JAILBOX_BIN_DIR=str(alternate),
            fail="not an owned jailbox Git review command",
        )
        self.assertEqual(os.readlink(helper), str(self.root / "user-owned-helper"))
        preserved()


if __name__ == "__main__":
    unittest.main()
