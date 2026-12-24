from pathlib import Path
import sys
import unittest
import os
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project
from cli_fixture import ROOT

RESOURCES = {
    "container": ("", "-proxy"),
    "network": ("-net", "-net-internal", "-net-external"),
    "volume": ("-home",),
    "image": ("-dev", "-image", "-proxy"),
}
POLICIES = (None, "false", "true", "corrupt", "")
DEV = {"JAILBOX_CONFIG_DEV_IMAGE": "example.invalid/dev"}


class Lifecycle(Project):
    def setUp(self):
        super().setUp()
        self.bin = self.root / "bin"
        self.bin.mkdir()
        self.podman = self.bin / "podman"
        self.podman.write_bytes(
            f"#!{sys.executable} -ISB\n".encode()
            + (ROOT / "tests/fixtures/lifecycle-podman.py").read_bytes()
        )
        self.podman.chmod(0o755)
        self.engine = self.root / "engine"
        self.engine.mkdir()
        self.actions = self.engine / "actions"
        self.local = self.state / "jailbox/projects" / self.name[-12:]
        self.config = self.project / "jailbox.conf"
        self.config.write_text("READONLY_PATHS=\n")
        self.env.update(PATH=f"{self.bin}:{os.environ['PATH']}", FAKE_PODMAN_STATE=str(self.engine))

    def add(self, kind, suffix="", labels="", owner=None):
        path = self.engine / f"{kind}.{owner or self.name}{suffix}"
        path.write_text(labels)
        return path

    def home(self, policy):
        return self.add(
            "volume", "-home", "" if policy is None else f"jailbox.ephemeral-home={policy}"
        )

    def output(self, command, status=0, **env):
        result = self.launch(command, status=status, env=env)
        return (result.stdout + result.stderr).decode().strip()

    def test_stop(self):
        self.assertEqual(self.output("stop"), "No jailbox resources to stop.")
        self.assertFalse(self.actions.exists())
        proxy = self.add("container", "-proxy")
        self.launch("stop")
        self.assertFalse(proxy.exists())
        self.launch("stop")
        self.local.mkdir(parents=True)
        identity = self.local / "gitconfig"
        identity.write_text("keep")
        for labels in ("", "jailbox.project=/somewhere/else", "com.example.owner=someone"):
            key = self.local / "key"
            key.touch()
            targets = [
                self.add("container"),
                self.add("container", "-proxy", labels),
                self.add("network", "-net"),
            ]
            home = self.home(None)
            self.launch("stop")
            self.assertFalse(any(p.exists() for p in [key, *targets]))
            self.assertTrue(home.exists())
            self.assertEqual(identity.read_text(), "keep")

    def test_detection_errors(self):
        self.local.mkdir(parents=True)
        key = self.local / "key"
        key.touch()
        for kind in RESOURCES:
            out = self.output(
                "stop" if kind == "container" else "--clean",
                None,
                FAKE_PODMAN_EXISTS_ERROR_KIND=kind,
            )
            self.assertRegex(out, f"could not determine whether {kind}.*Podman")
            self.assertTrue(key.is_file())
            self.assertFalse(self.actions.exists())

    def test_tools(self):
        self.env["PATH"] = str(self.bin)
        target = self.add("container")
        self.launch("stop")
        self.assertFalse(target.exists())
        self.podman.rename(self.root / "podman")
        for cmd in ("stop", "up"):
            self.assertIn("required command not found: podman", self.output(cmd, None))
        for (
            tool
        ) in "bash sh dirname basename readlink cat mktemp tr cut sed awk grep id rm find".split():
            (self.bin / tool).symlink_to(shutil.which(tool))
        self.config.write_text("NOT A CONFIG\n")
        self.uninstall()
        (self.root / "podman").rename(self.podman)
        for tool in ("ssh", "ssh-keygen"):
            (self.bin / tool).symlink_to(shutil.which(tool))
        for cmd in ("stop", "reset", "status", "ssh-config", "--clean"):
            self.launch(cmd)
        self.uninstall()
        self.assertIn("no Containerfile found", self.output("up", None))

    def uninstall(self):
        result = self.command(self.frontend, "--uninstall", status=None)
        self.assertIn(b"not an installed copy", result.stderr + result.stdout)

    def test_clean(self):
        others = [
            self.add(kind, suffix, f"jailbox.project={self.project}", "jailbox-other-0123456789ab")
            for kind, suffix in [("container", ""), ("volume", "-home"), ("network", "-net")]
        ]
        others.extend(
            self.add("image", owner=owner) for owner in ("external-dev", "other-project-dev")
        )
        for foreign in (None, "volume", "network"):
            self.local.mkdir(parents=True)
            (self.local / "key").touch()
            targets = [
                self.add(kind, suffix, "jailbox.project=/somewhere/else" if foreign == kind else "")
                for kind, suffixes in RESOURCES.items()
                for suffix in suffixes
            ]
            self.assertIn(
                "permanently deletes",
                self.output("--clean", JAILBOX_CONFIG_DEV_IMAGE="external-dev"),
            )
            self.assertFalse(any(p.exists() for p in [self.local, *targets]))
            self.launch("--clean")
            self.assertTrue(all(p.is_file() for p in others))

    def test_legacy(self):
        for suffix in RESOURCES["container"]:
            for label in ("", f"jailbox.project={self.project}", "jailbox.project=/somewhere/else"):
                path = self.add("container", suffix, label)
                out = self.output("up", None, **DEV)
                self.assertIn("jailbox stop", out)
                self.assertNotIn("does not own", out)
                self.assertFalse(self.actions.exists())
                path.unlink()

    def test_precedence(self):
        self.add("container")
        for present in (True, False):
            out = self.output("up", 1, JAILBOX_CONFIG_EPHEMERAL_HOME="invalid")
            self.assertIn("invalid EPHEMERAL_HOME", out)
            self.assertNotIn("jailbox stop", out)
            self.assertFalse(self.actions.exists())
            if present:
                self.launch("stop")
                self.actions.unlink()
        out = self.output("up", None, JAILBOX_EDITOR="not-an-editor", **DEV)
        self.assertNotRegex(out, "invalid EDITOR=|neither 'codium' nor 'code'")
        self.assertIn("Using dev image: example.invalid/dev", out)

    def test_help(self):
        out = self.output("--help")
        for text in (
            "Usage:",
            "|stop|",
            "[up|",
            "Stop and remove this project's jailbox containers",
            "Launch the sandbox using environment configuration",
        ):
            self.assertIn(text, out)

    def test_identity(self):
        link = self.root / "link"
        link.symlink_to(self.project)
        for spelling in (
            self.project,
            os.path.relpath(self.project),
            "./" + os.path.relpath(self.project) + "/.",
            link,
        ):
            target = self.add("container")
            self.launch("stop", cwd=spelling)
            self.assertFalse(target.exists())

    def test_no_replace(self):
        for name in ("container.go", "network.go"):
            self.assertNotRegex(
                (ROOT / "src/host/core/internal/resources" / name).read_text(),
                "--replace|Replacing existing",
            )

    def test_retention(self):
        for policy in POLICIES:
            targets = [
                self.add(kind, suffix)
                for kind in ("container", "network")
                for suffix in RESOURCES[kind]
            ]
            dev = self.add("image", "-dev")
            home = self.home(policy)
            out = self.output("stop", JAILBOX_CONFIG_EPHEMERAL_HOME="invalid")
            self.assertFalse(any(p.exists() for p in targets))
            self.assertTrue(dev.exists())
            self.assertEqual(home.exists(), policy != "true")
            if policy in ("", "corrupt"):
                self.assertRegex(out, "corrupt.*preserving")

    def test_inspection(self):
        self.add("container")
        self.add("network", "-net")
        self.home("true")
        env = {"FAKE_PODMAN_INSPECT_ERROR_KIND": "volume"}
        out = self.output("stop", None, **env)
        self.assertIn("could not inspect retention metadata", out)
        self.assertNotRegex(out, "jailbox --clean|corrupt")
        self.assertFalse(self.actions.exists())
        self.launch("--clean", env=env)

    def test_recovery(self):
        for policy in POLICIES:
            for requested in ("false", "true"):
                with self.subTest(policy=policy, requested=requested):
                    self.actions.unlink(missing_ok=True)
                    home = self.home(policy)
                    compatible = policy in (None, "false") and requested == "false"
                    if not compatible:
                        self.add("network", "-net", "jailbox.config-digest=stale")
                    env = dict(DEV, JAILBOX_CONFIG_EPHEMERAL_HOME=requested)
                    out = self.output("up", None, **env)
                    self.assertFalse(self.actions.exists())
                    if not compatible:
                        recovery = "stop" if policy == "true" else "reset"
                        self.assertIn("jailbox " + recovery, out)
                        if recovery == "reset":
                            self.assertRegex(
                                out,
                                "Save needed home files first.*run 'jailbox reset'.*permanently deletes.*preserves the sandbox Git clone",
                            )
                        self.launch(recovery, env=env)
                        out = self.output("up", None, **env)
                        self.assertFalse(home.exists())
                    self.assertIn("Using dev image", out)

    def test_vanished(self):
        for kind, suffix in (
            ("container", ""),
            ("network", "-net"),
            ("volume", "-home"),
            ("image", "-image"),
        ):
            targets = [self.add("container"), self.add("network", "-net"), self.home("true")]
            self.add("image", "-image")
            self.output(
                "--clean" if kind == "image" else "stop", FAKE_PODMAN_VANISH_NAME=self.name + suffix
            )
            self.assertFalse(any(p.exists() for p in targets))
            (self.engine / "vanished").unlink()
        self.add("container")
        network = self.add("network", "-net")
        self.output("stop", None, FAKE_PODMAN_VANISH_NAME=self.name, FAKE_PODMAN_RECHECK_ERROR="1")
        self.assertTrue(network.exists())

    def test_interrupted(self):
        home = self.home("false")
        network = self.add("network", "-net", "jailbox.config-digest=stale")
        out = self.output("up", None, **DEV)
        self.assertIn("jailbox stop", out)
        self.assertNotIn("jailbox --clean", out)
        self.assertFalse(self.actions.exists())
        self.launch("stop")
        self.assertIn("Using dev image", self.output("up", None, **DEV))
        self.assertTrue(home.exists())
        container = self.add("container")
        self.add("network", "-net")
        self.home("true")
        out = self.output("stop", None, FAKE_PODMAN_REMOVE_ERROR_NAME=self.name + "-net")
        self.assertFalse(container.exists())
        self.assertTrue(home.exists())
        self.assertIn(f"could not remove network '{self.name}-net'", out)
        self.assertIn("retry the cleanup after resolving the error", out)
        self.assertNotIn("jailbox --clean", out)
        self.launch("stop")
        self.assertFalse(home.exists() or network.exists())

    def test_orphaned_credentials(self):
        self.config.write_text("invalid configuration\n")
        self.config.chmod(0)
        self.launch("stop")
        self.config.chmod(0o600)
        for missing in (False, True):
            if missing:
                self.config.unlink()
            generation = self.local / "ssh-generation"
            (generation / "server").mkdir(parents=True)
            partial = self.local / ".ssh-generation.interrupted"
            partial.mkdir()
            key = generation / "key"
            key.touch()
            identity = self.local / "gitconfig"
            identity.write_text("keep")
            container = self.add("container")
            self.output("stop", None, FAKE_PODMAN_REMOVE_ERROR_NAME=self.name)
            self.assertTrue(key.is_file())
            container.unlink()
            self.assertIn("Removed orphaned SSH credentials", self.output("stop"))
            self.launch("stop")
            self.assertFalse(generation.exists() or partial.exists())
            self.assertEqual(identity.read_text(), "keep")


if __name__ == "__main__":
    unittest.main()
