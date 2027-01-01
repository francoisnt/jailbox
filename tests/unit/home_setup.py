from pathlib import Path
import sys
import unittest
import os
import select
import shutil
import signal
import subprocess
import time
from contextlib import contextmanager

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import FaultMachine
from cli_fixture import ROOT

SCRIPTS = dict(
    JAILBOX_CONFIG_HOME_SETUP_SCRIPT="setup", JAILBOX_CONFIG_SETUP_INPUT_SCRIPT="provider"
)
EPHEMERAL = dict(JAILBOX_CONFIG_EPHEMERAL_HOME="true")
PENDING = "pending or unverified setup"


class Setup(FaultMachine):
    def setUp(self):
        super().setUp()
        self.env.update(
            SCRIPTS,
            SETUP_TEST_PROJECT=str(self.project),
            SETUP_TEST_ROOT=str(self.root),
            CONVERGENCE_EXEC_PROJECT=str(self.generation.parent / "git-relay/clone"),
            CONVERGENCE_REAL_SLEEP=shutil.which("sleep"),
        )
        self.calls = self.root / "calls"
        self.record = self.generation.parent / "home-setup-complete"
        self.marker = self.engine / f"home-generation.{self.name}-home"
        self.grant = self.state / "jailbox/permissions" / f"{self.name[-12:]}-setup"
        self.scripts()

    def scripts(self, provider="", setup=""):
        for name, body in [
            ("provider", r"printf 'home-setup-test-payload\000\377\n\n'" + "\n" + provider),
            ("setup", 'cat > "$SETUP_TEST_ROOT/received"\n' + setup),
        ]:
            directory = "SETUP_TEST_PROJECT" if name == "provider" else "CONVERGENCE_EXEC_PROJECT"
            path = self.project / name
            path.write_text(f"""#!/bin/sh
set -eu
test "$#" = 0
test "$PWD" = "${directory}"
printf '%s\\n' {name} >> "$SETUP_TEST_ROOT/calls"
{body}
""")
            path.chmod(0o755)

    def test_first_launch_portal(self):
        portal = self.state / "jailbox/portals" / self.name
        self.scripts(setup="exit 43")
        self.failed("HOME_SETUP_SCRIPT failed", status=43, **EPHEMERAL)
        self.assertFalse(portal.exists())
        self.scripts(setup='echo saved > "$TEST_PORTAL/result"\nexit 43')
        self.failed("HOME_SETUP_SCRIPT failed", status=43, TEST_PORTAL=str(portal), **EPHEMERAL)
        self.assertEqual((portal / "result").read_text(), "saved\n")
        self.assertTrue((self.generation.parent / "project-identity").is_file())

    def private_cleanup(self):
        for pattern in (".setup-*", ".home-setup-complete-*"):
            self.assertFalse(list(self.record.parent.glob(pattern)))

    def failed(self, message, command="up", status=1, **env):
        result = self.launch(command, status=status, env=env)
        self.assertNotIn(b"Sandbox is ready", result.stdout)
        error = result.stderr.decode()
        self.assertIn(message, error)
        return error

    def protected(self):
        for name in ("setup", "provider"):
            self.assertIn(f"anchor\t{name}", self.rules())

    def test_validation(self):
        (self.project / "scripts").mkdir()
        (self.project / "linked").symlink_to(".")
        (self.project / "link").symlink_to("setup")
        for key in SCRIPTS:
            for path in ("../setup", "/setup", "link", "linked/setup", "scripts", "missing"):
                self.failed(key.removeprefix("JAILBOX_CONFIG_"), **{key: path})
            (self.project / "setup").chmod(0o644)
            self.failed("readable executable regular file", **{key: "setup"})
            self.scripts()
        self.failed(
            "SETUP_INPUT_SCRIPT requires HOME_SETUP_SCRIPT", JAILBOX_CONFIG_HOME_SETUP_SCRIPT=""
        )
        self.assertFalse(self.log.read_bytes())
        for path in SCRIPTS.values():
            self.failed(
                "setup input or recipient changed",
                CONVERGENCE_REPLACE_SETUP=str(self.project / path),
            )
            self.assertFalse(self.calls.exists() or self.volume.exists())
            self.private_cleanup()
            self.scripts()
        self.failed("live process hardening", CONVERGENCE_SESSION_RESULT="hardening", **EPHEMERAL)
        self.assertFalse(self.calls.exists() or self.volume.exists())
        self.private_cleanup()

    def test_ephemeral(self):
        self.env.update(EPHEMERAL)
        result = self.up()
        self.assertEqual(self.volume.read_text().strip(), "true")
        self.assertEqual(self.calls.read_text(), "provider\nsetup\n")
        received = self.root / "received"
        self.assertEqual(received.read_bytes(), b"home-setup-test-payload\0\xff\n\n")
        first = self.record.read_bytes()
        self.assertEqual(first, self.marker.read_bytes())
        self.protected()
        for content in (
            self.log.read_bytes(),
            result.stdout,
            result.stderr,
            *self.snapshot().values(),
        ):
            self.assertNotIn(b"home-setup-test-payload", content)
        self.private_cleanup()
        setup = self.project / "setup"
        setup.write_text("edit without a shebang\n")
        setup.chmod(0o644)
        other = (self.project / "provider").rename(self.project / "other-provider")
        self.up()
        inspections = self.root / "volume-inspections"
        self.launch("connection-info", env={"CONVERGENCE_VOLUME_INSPECTIONS": str(inspections)})
        self.assertEqual(inspections.read_text().strip(), self.name + "-home")
        self.launch("exec", "true")
        self.failed("jailbox stop", JAILBOX_CONFIG_SETUP_INPUT_SCRIPT=other.name)
        self.command("podman", "stop", self.name)
        self.failed("SETUP_INPUT_SCRIPT path does not exist")
        other.rename(self.project / "provider")
        self.up()
        self.assertEqual(self.calls.read_text(), "provider\nsetup\n")
        self.record.write_text(f"{1:064d}\n")
        self.failed(PENDING, "connection-info")
        self.record.unlink()
        self.failed(PENDING, "connection-info")
        error = self.failed(PENDING, JAILBOX_CONFIG_EPHEMERAL_HOME="false")
        self.assertIn("run 'jailbox stop' to delete the recorded ephemeral home", error)
        self.assertNotRegex(error, "Keep EPHEMERAL_HOME|jailbox reset|--clean")
        self.launch("stop", env={"JAILBOX_CONFIG_HOME_SETUP_SCRIPT": "missing"})
        self.assertFalse(self.volume.exists() or self.record.exists())
        self.scripts()
        del self.env["JAILBOX_CONFIG_SETUP_INPUT_SCRIPT"]
        self.up()
        self.assertFalse(received.read_bytes())
        self.assertNotEqual(first, self.record.read_bytes())
        self.launch("stop", status=None, env={"CONVERGENCE_FAIL_RECORD_REMOVAL": "true"})
        self.assertFalse(self.volume.exists())
        self.assertTrue(self.record.is_file())
        self.launch("stop")
        self.assertFalse(self.record.exists())

    def test_retention(self):
        for key in SCRIPTS:
            del self.env[key]
        config = self.project / "jailbox.conf"
        consent = b"yes\n"
        for scripts in ({}, SCRIPTS):
            digests = {}
            for retention in ("true", None, "false"):
                env = dict(scripts, JAILBOX_CONFIG_DEV_IMAGE="localhost/convergence")
                if retention:
                    env["JAILBOX_CONFIG_EPHEMERAL_HOME"] = retention
                config.write_text(
                    "".join(f"{k.removeprefix('JAILBOX_CONFIG_')}={v}\n" for k, v in env.items())
                )
                self.log.write_bytes(b"")
                result = self.command(ROOT / "bin/jailbox", "--no-editor", data=consent)
                if scripts:
                    consent = b""
                    self.protected()
                expected = retention or "false"
                ephemeral = expected == "true"
                message = "ephemeral and deleted" if ephemeral else "persistent and kept"
                self.assertIn(f"Home is {message} on stop.", result.stdout.decode().splitlines())
                self.assertEqual(self.volume.read_text().strip(), expected)
                env["JAILBOX_CONFIG_PROTECTION_ANCHORS_0"] = "jailbox.conf"
                self.up(**env)
                self.assertIn(
                    f"ephemeral_home\t{expected}".encode(),
                    self.launch("connection-info", env=env).stdout.split(b"\0"),
                )
                digests[retention] = self.container.read_bytes()
                self.launch("stop", env=env)
                self.assertEqual(self.volume.is_file(), not ephemeral)
            self.assertNotEqual(digests[None], digests["true"])
            self.assertEqual(digests[None], digests["false"])
            if not scripts:
                self.up(**SCRIPTS, JAILBOX_CONFIG_PROTECTION_ANCHORS_0="jailbox.conf")
                self.assertFalse(self.calls.exists() or self.record.exists())
                self.launch("reset")
        self.assertTrue(self.volume.is_file() and self.record.is_file())
        self.env["JAILBOX_CONFIG_HOME_SETUP_SCRIPT"] = "setup"
        before = self.calls.read_bytes()
        self.failed("Set EPHEMERAL_HOME=false", **EPHEMERAL)
        self.up()
        self.assertEqual(before, self.calls.read_bytes())
        preserved = {p: p.read_bytes() for p in (self.grant, self.record.parent / "ssh-port")}
        config.write_text("malformed\n")
        snapshot = self.snapshot()
        self.log.write_bytes(b"")
        self.assertNotRegex(
            self.failed("could not inspect retention", "reset", CONVERGENCE_INSPECT_ERROR="volume"),
            "corrupt|jailbox (reset|stop|--clean)",
        )
        self.assert_unchanged(snapshot)
        self.failed("could not remove container", "reset", CONVERGENCE_FAIL_REMOVE=self.name)
        self.assertTrue(all(p.is_file() for p in (self.volume, self.record, self.key)))
        warning = self.launch(
            "reset",
            env={
                "JAILBOX_CONFIG_EPHEMERAL_HOME": "bad",
                "JAILBOX_CONFIG_HOME_SETUP_SCRIPT": "missing",
            },
        )
        self.assertIn(
            b"permanently deletes all home contents but preserves the sandbox Git clone",
            warning.stderr,
        )
        config.unlink()
        self.launch("reset")
        for p, data in preserved.items():
            self.assertEqual(p.read_bytes(), data)
        self.assertFalse(any(p.exists() for p in (self.volume, self.record, self.generation)))
        self.assertEqual(self.launch("status").stdout.strip(), b"absent")
        self.volume.write_text("false\n")
        self.up(JAILBOX_CONFIG_EPHEMERAL_HOME="false")
        self.assertEqual(self.calls.read_bytes(), before)
        self.assertFalse(self.record.exists())
        self.launch("--clean")
        self.assertTrue(self.grant.is_file())

    @contextmanager
    def launching(self, **env):
        with subprocess.Popen(
            [self.core, "up"],
            cwd=self.project,
            env=self.env | env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        ) as child:
            try:
                yield child
            finally:
                if child.poll() is None:
                    child.kill()
                    child.communicate()

    def test_provider_rollback(self):
        self.scripts(provider="exit 42")
        fifo = self.root / "rollback"
        marker = fifo.with_suffix(".ready")
        for path in (fifo, marker):
            os.mkfifo(path)
        start = time.time()
        with (
            open(marker, "r+b", buffering=0) as ready,
            open(fifo, "r+b", buffering=0) as release,
            self.launching(CONVERGENCE_ROLLBACK_FIFO=str(fifo)) as child,
        ):
            self.assertTrue(select.select([ready], [], [], 15)[0])
            self.assertEqual(ready.readline(), b"ready\n")
            observed = time.time()
            for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
                child.send_signal(sig)
            released = time.time()
            release.write(b"release\n")
            out, err = child.communicate(timeout=30)
            print(
                f"provider failure|launch|{start}|rollback ready|{observed}|release|{released}|exit|{time.time()}"
            )
            self.assertEqual(child.returncode, 42, err)
        self.assertIn(b"SETUP_INPUT_SCRIPT failed", err)
        self.assertNotIn(b"Sandbox is ready", out)
        self.assertEqual(self.calls.read_text(), "provider\n")
        self.assertFalse(self.volume.exists() or self.record.exists())
        self.assertIn(b"relaunch to create a new home", err)
        self.assertNotIn(b"jailbox stop", err)
        self.private_cleanup()
        invalid = {"JAILBOX_CONFIG_HOME_SETUP_SCRIPT": "missing"}
        self.assertEqual(self.launch("status", env=invalid).stdout.strip(), b"absent")
        self.scripts()
        self.up()
        self.launch("stop")
        self.assertTrue(self.volume.is_file())
        self.launch("--clean", env=invalid)
        self.scripts(setup="exit 43")
        self.assertIn(
            "run 'jailbox stop' to delete the recorded ephemeral home",
            self.failed(
                "HOME_SETUP_SCRIPT failed",
                status=43,
                CONVERGENCE_FAIL_REMOVE=self.name,
                **EPHEMERAL,
            ),
        )
        self.assertTrue(self.volume.is_file() and self.key.is_file())
        self.launch("stop")
        self.assertIn(
            "relaunch to create a new home",
            self.failed("HOME_SETUP_SCRIPT failed", status=43, **EPHEMERAL),
        )
        self.assertFalse(self.volume.exists() or self.record.exists())
        self.private_cleanup()

    def test_completion(self):
        advice = "Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone.*original launch.*--config.*matching machine environment"
        message = "The persistent home is retained"
        error = self.failed(message, SETUP_TEST_MV_FAILURE="before")
        self.assertEqual(error.count(message), 1)
        self.assertRegex(error, advice)
        self.assertEqual(self.calls.read_text().splitlines()[-1], "setup")
        self.assertTrue(self.volume.is_file())
        self.assertFalse(self.record.exists())
        self.private_cleanup()
        for command in ("up", "connection-info"):
            error = self.failed(PENDING, command, **EPHEMERAL)
            self.assertRegex(error, advice)
            self.assertNotRegex(error, "EPHEMERAL_HOME=false|--clean|jailbox stop")
        self.launch("reset")
        self.calls.write_bytes(b"")
        self.up(**EPHEMERAL)
        self.assertEqual(self.volume.read_text().strip(), "true")
        self.assertEqual(self.calls.read_text(), "provider\nsetup\n")
        self.assertEqual(self.marker.read_bytes(), self.record.read_bytes())
        self.launch("stop")
        self.assertFalse(self.volume.exists() or self.record.exists())
        self.assertNotRegex(
            self.failed("Repeat your original launch", SETUP_TEST_MV_FAILURE="after"),
            "jailbox (reset|stop|--clean)",
        )
        self.assertEqual(self.marker.read_bytes(), self.record.read_bytes())
        before = self.calls.read_bytes()
        start = time.time()
        self.up()
        print(f"retained setup marker|retry|{start}|exit|{time.time()}")
        self.assertEqual(self.calls.read_bytes(), before)
        self.launch("reset")

    def interrupt(self, name, sig):
        marker = self.root / f"{name}-started"
        with self.launching() as child:
            deadline = time.monotonic() + 5
            while not marker.exists() or not marker.stat().st_size:
                self.assertLess(time.monotonic(), deadline)
                time.sleep(0.05)
            child.send_signal(sig)
            _, error = child.communicate(timeout=15)
            self.assertEqual(child.returncode, 128 + sig, error)
            self.assertIn(b"home setup was interrupted", error)
            return error

    def test_interrupt(self):
        self.scripts(
            provider="""(
    for attempt in 1 2 3 4 5 6 7 8 9 10; do
        if [ -f "$SETUP_TEST_ROOT/provider-release" ]; then
            : > "$SETUP_TEST_ROOT/provider-child-survived"
            exit 0
        fi
        "$CONVERGENCE_REAL_SLEEP" 0.2
    done
) &
echo 'provider diagnostic before interruption' >&2
echo "$$" > "$SETUP_TEST_ROOT/provider-started"
wait"""
        )
        err = self.interrupt("provider", signal.SIGINT)
        self.assertIn(b"provider diagnostic before interruption", err.splitlines())
        self.assertIn(b"Fix the setup error, then relaunch", err)
        self.assertNotIn(b"Killed", err)
        (self.root / "provider-release").touch()
        time.sleep(0.4)
        self.assertFalse(
            any(
                p.exists()
                for p in (self.root / "provider-child-survived", self.volume, self.record)
            )
        )
        self.private_cleanup()
        self.scripts(
            setup='echo "$$" > "$SETUP_TEST_ROOT/setup-started"\nexec "$CONVERGENCE_REAL_SLEEP" 30'
        )
        self.interrupt("setup", signal.SIGTERM)
        with self.assertRaises(ProcessLookupError):
            os.kill(int((self.root / "setup-started").read_text()), 0)
        self.assertTrue(self.volume.is_file())
        self.assertFalse(self.record.exists())
        self.private_cleanup()
        self.failed(PENDING)
        self.scripts()
        self.launch("reset")
        self.up()
        self.assertEqual(self.volume.read_text().strip(), "false")
        self.assertEqual(self.marker.read_bytes(), self.record.read_bytes())
        self.launch("--clean")


if __name__ == "__main__":
    unittest.main()
