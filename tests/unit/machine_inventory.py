from pathlib import Path
import sys
import unittest
import shutil
import os

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import Project
from cli_fixture import ROOT


class Inventory(Project):
    def test_discovery(self):
        tools = self.root / "bin"
        tools.mkdir()
        home = self.root / "home"
        home.mkdir()
        config = self.project / "jailbox.conf"
        config.write_text("invalid configuration\n")
        self.env.update(
            HOME=str(home),
            PATH=str(tools),
            JAILBOX_CONFIG_UNDECLARED="invalid",
            JAILBOX_CONFIG_CPU_LIMIT="invalid",
        )
        binary = self.root / "source/jailbox"
        binary.parent.mkdir()
        shutil.copy(self.core, binary)
        self.core = binary

        def refuse(*args):
            result = self.launch(*args, status=None)
            self.assertFalse(result.stdout, result)
            self.assertTrue(result.stderr, result)

        def success(command, expected):
            result = self.launch(command)
            self.assertEqual(result.stdout, expected.encode() + b"\n")
            self.assertFalse(result.stderr, result)

        scalar = "DEV_IMAGE DEV_CONTAINERFILE DEV_BUILD_CONTEXT DEV_TARGET_STAGE MEMORY_LIMIT CPU_LIMIT PIDS_LIMIT EPHEMERAL_HOME HOME_SETUP_SCRIPT SETUP_INPUT_SCRIPT GIT_RELAY GIT_RELAY_PROJECT_CONFIG"
        arrays = "EGRESS_ALLOW READONLY_PATHS REVIEW_REQUIRED_PATHS PROTECTION_ANCHORS WRITABLE_PATHS HIDDEN_PATHS GIT_RELAY_ALLOW"
        success(
            "config-schema",
            "\n".join(
                f"{key}\t{kind}"
                for kind, keys in [("scalar", scalar), ("array", arrays)]
                for key in keys.split()
            ),
        )
        refuse("status")
        help_text = self.launch("--help").stdout.decode()
        for command in ("config-schema", "status"):
            refuse(command, "extra")
            refuse(command, "--config", "/missing")
            self.assertRegex(help_text, rf"(\[|\|){command}(\||\])")
            self.assertRegex(help_text, rf"(?m)^  {command} +")
        podman = tools / "podman"
        podman.write_bytes(
            b"#!"
            + os.fsencode(sys.executable)
            + b" -ISB\n"
            + (ROOT / "tests/fixtures/inventory_podman.py").read_bytes()
        )
        podman.chmod(0o755)
        calls = self.root / "calls"
        self.env.update(
            TEST_PREFIX=self.name, TEST_CALLS=str(calls), TEST_FAULT="", TEST_PARTIAL=""
        )
        resources = [
            self.name + s for s in ("", "-proxy", "-net", "-net-internal", "-net-external", "-home")
        ]
        for present in [[], *([name] for name in resources), resources]:
            for running in ("true", "false"):
                self.env.update(TEST_PRESENT=" ".join(present), TEST_RUNNING=running)
                calls.write_text("")
                expected = "stopped" if present else "absent"
                if self.name in present and running == "true":
                    expected = "running"
                success("status", expected)
                self.assertEqual(len(calls.read_text().splitlines()), 4 + (self.name in present))
        self.env.update(TEST_RUNNING="true")
        other = self.root / "other-project"
        other.touch()
        self.env.update(TEST_PRESENT="", TEST_OTHER_NETWORK=str(other))
        success("status", "absent")
        self.assertFalse(other.exists())
        del self.env["TEST_OTHER_NETWORK"]
        self.env.update(TEST_PRESENT=" ".join(resources))
        for fault in [self.name, self.name + "-proxy", "networks", self.name + "-home", "inspect"]:
            for partial in ("", "absent\n", "true\n"):
                self.env.update(TEST_FAULT=fault, TEST_PARTIAL=partial)
                refuse("status")
        self.env.update(TEST_FAULT="")
        for malformed in ("", "garbage", "true\n", "false\nextra", "true\r"):
            self.env.update(TEST_RUNNING=malformed)
            refuse("status")
        alias = self.root / "alias"
        alias.symlink_to(self.project)
        self.project = alias
        self.env.update(TEST_RUNNING="true", PWD=str(alias))
        success("status", "running")
        self.assertFalse(self.state.exists())
        self.assertEqual(config.read_text(), "invalid configuration\n")


if __name__ == "__main__":
    unittest.main()
