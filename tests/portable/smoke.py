"""Check the native archive and transitions between checkout and release installs."""

from pathlib import Path
import filecmp
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest

from release_install import uninstall, verify
from distribution import installation, unpack, platform as native_platform
from syntax import ROOT, check

VERSION = "v9.9.9"
INSTALL = ROOT / "src/install.sh"


def build():
    platform = native_platform()
    subprocess.run(["python3", "scripts/build-tarball.py", VERSION], cwd=ROOT, check=True)
    archive = ROOT / f"dist/jailbox-{VERSION}-{platform}.tar.gz"
    latest = ROOT / f"dist/jailbox-latest-{platform}.tar.gz"
    assert filecmp.cmp(archive, latest, shallow=False)
    with tarfile.open(latest) as tar:
        paths = {Path(name).relative_to(f"jailbox-{VERSION}") for name in tar.getnames()}
    for path in (
        "jailcore",
        "jailbox",
        "libexec/jailbox",
        "libexec/jailbox-core",
        "libexec/linux-amd64/jailbox-container",
        "libexec/linux-arm64/jailbox-container",
        "install.sh",
    ):
        assert Path(path) in paths, path
    for path in paths:
        assert not path.parts or path.parts[0] not in {"src", "scripts", "tests", "plans"}, path
        assert path.suffix not in {".go", ".py"} and path.name not in {"go.mod", "go.sum"}, path
    verify(archive.parent, VERSION, platform)
    return archive


class Install(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        check()
        cls.archive = build()

    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix=".portable-smoke-", dir=ROOT)
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.env = installation(self.root)
        self.target = self.root / "share/jailbox"
        self.cli = self.root / "bin/jailbox"

    def refuse(self, diagnostic, script=INSTALL, **env):
        result = subprocess.run(
            ["bash", script],
            cwd=ROOT,
            env=self.env | env,
            stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT,
            text=True,
        )
        self.assertNotEqual(result.returncode, 0, result)
        self.assertIn(diagnostic, result.stdout)

    def version(self, expected):
        self.assertEqual(
            subprocess.check_output([self.cli, "--version"], text=True).strip(),
            "jailbox " + expected,
        )

    def test_transitions(self):
        subprocess.run([INSTALL], cwd=ROOT, env=self.env, check=True)
        subprocess.run([self.cli, "--help"], check=True, stdout=subprocess.DEVNULL)
        target = self.target
        for original, installed in [
            (ROOT / "README.md", target / "README.md"),
            (INSTALL, target / "install.sh"),
        ]:
            self.assertEqual(original.read_bytes(), installed.read_bytes())
        subprocess.run(["diff", "-r", ROOT / "docs", target / "docs"], check=True)
        for path in (
            "jailbox-core",
            "linux-amd64/jailbox-container",
            "linux-arm64/jailbox-container",
        ):
            self.assertTrue(os.access(target / "libexec" / path, os.X_OK))
        self.assertTrue((self.root / "bin/git-remote-jailbox").is_symlink())
        self.assertFalse((target / "go.mod").exists())
        for path in (
            "container/runtime/bin/jailbox-start",
            "libexec/images/Containerfile",
            "libexec/images/Containerfile.template",
        ):
            self.assertTrue(os.access(target / path, os.R_OK))
        for path in (
            "setup.sh",
            "select-user-id.awk",
            "checks",
            "runtime/bin/jailbox-write-editor-settings",
            "runtime/bin/jailbox-manage-proxy",
            "runtime/lib/jailbox/readonly-mount.awk",
            "runtime/lib/jailbox/authentication-mount.awk",
            "runtime/lib/jailbox/process-hardening.awk",
        ):
            self.assertFalse((target / "container" / path).exists())
        self.version("dev")
        unpack(self.archive, self.root)
        bundle = self.root / f"jailbox-{VERSION}"
        subprocess.run(["bash", bundle / "install.sh"], env=self.env, check=True)
        self.version("9.9.9")
        schema = subprocess.check_output([self.root / "bin/jailcore", "config-schema"], text=True)
        for key in ("HOME_SETUP_SCRIPT", "SETUP_INPUT_SCRIPT"):
            self.assertIn(key + "\tscalar", schema.splitlines())
        project = self.root / "setup-project"
        project.mkdir()
        for name in ("setup-home", "setup-input"):
            script = project / name
            script.write_text("#!/bin/sh\nexit 77\n")
            script.chmod(0o755)
        subprocess.run([self.cli, "init"], cwd=project, check=True)
        config = project / "jailbox.conf"
        self.assertNotIn("HOST_COMMAND_POLICY", schema + config.read_text())
        config.write_text(
            "DEV_IMAGE=local/setup-test\nGIT_RELAY=off\nHOME_SETUP_SCRIPT=setup-home\nSETUP_INPUT_SCRIPT=setup-input\n"
        )
        subprocess.run([self.cli, "--config", config.name, "validate"], cwd=project, check=True)
        for name in ("README.md", "VERSION"):
            self.assertEqual((target / name).read_bytes(), (bundle / name).read_bytes())
        subprocess.run(["diff", "-r", bundle / "docs", target / "docs"], check=True)
        # Replace the inode to avoid stale macOS code signatures.
        core = bundle / "libexec/jailbox-core"
        replacement = core.with_suffix(".new")
        shutil.copy2(ROOT / "src/libexec/jailbox-core", replacement)
        replacement.replace(core)
        self.refuse("incompatible jailbox program", bundle / "install.sh")
        self.version("9.9.9")
        subprocess.run([INSTALL], cwd=ROOT, env=self.env, check=True)
        self.assertTrue(self.cli.is_symlink())
        self.assertTrue((target / ".jailbox-install").is_file())
        self.version("dev")
        self.assertFalse((target / "VERSION").exists())
        uninstall(self.root, self.env)

    def test_refusals(self):
        self.cli.parent.mkdir()
        original = self.root / "original"
        self.cli.symlink_to(original)
        parent = self.root / "parent"
        parent.write_text("parent file\n")
        self.refuse("could not resolve install target", JAILBOX_INSTALL_DIR=str(parent / "jailbox"))
        self.assertEqual(parent.read_text(), "parent file\n")
        self.assertEqual(os.readlink(self.cli), str(original))
        self.target.mkdir(parents=True)
        user = self.target / "user-file"
        user.write_text("keep\n")
        self.refuse("refusing to replace unmanaged install directory")
        tools = self.root / "tools"
        tools.mkdir()
        shutil.copy(ROOT / "tests/fixtures/install-find.py", tools / "find")
        (tools / "find").chmod(0o755)
        for partial in ("", "user-file"):
            self.refuse(
                "could not inspect install target",
                PATH=f"{tools}:{os.environ['PATH']}",
                PARTIAL=partial,
                REAL_FIND=shutil.which("find"),
                FIND_FAILURE_TARGET=str(self.target),
            )
            self.assertEqual(user.read_text(), "keep\n")
            self.assertEqual(os.readlink(self.cli), str(original))


if __name__ == "__main__":
    unittest.main()
