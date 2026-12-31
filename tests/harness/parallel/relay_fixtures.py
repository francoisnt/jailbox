#!/usr/bin/env python3
"""Test relay fixture isolation and exact-resource cleanup without Podman."""

import contextlib
import io
import os
from pathlib import Path
import signal
from subprocess import CompletedProcess
import tempfile
import unittest
from unittest.mock import Mock, patch
import sys

tests = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(tests / "lib"))
sys.path.insert(0, str(tests / "e2e"))
from relay_fixture import (
    FixtureError,
    Interrupted,
    RelayFixture,
    directory,
    isolated_environment,
    podman_environment,
    write_file,
)
import relay
from relay import run_fixture
from relay_additional import check_transfer_cleanup, uninstall
from relay_retained import refused, worktree_snapshot, same_host
from relay_cancellation import Terminal


class FixtureTests(unittest.TestCase):
    def test_transfer_cleanup_requires_session_and_rejects_leftovers(self):
        with tempfile.TemporaryDirectory() as tmp:
            state = Path(tmp)
            with self.assertRaises(FixtureError):
                check_transfer_cleanup(state)
            session = state / "ssh-generation/git-relay-fixture"
            session.mkdir(parents=True)
            (state / "git-relay/mirror-origin").mkdir(parents=True)
            for name in ("scope.json", "remotes", "mirror-origin.binding"):
                (session / name).touch()
            check_transfer_cleanup(state)
            for name in ("mirror-origin.jailbox-hook-environment", "renamed-operation"):
                (session / name).touch()
                with self.assertRaises(FixtureError):
                    check_transfer_cleanup(state)
                (session / name).unlink()

    def test_refusal_requires_remote_error_not_attachment_failure(self):
        reason = "Read-only file system"
        refused(CompletedProcess([], 1, "", reason), reason)
        for status, diagnostic in (
            (0, reason),
            (255, reason),
            (-15, reason),
            (1, "attachment failed"),
        ):
            with self.subTest(status=status, diagnostic=diagnostic):
                with self.assertRaises(FixtureError):
                    refused(CompletedProcess([], status, "", diagnostic), reason)
        with self.assertRaises(FixtureError):
            refused(CompletedProcess([], 1, "", reason), "")

    def test_auth_output_is_checked_before_logging(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), os.environ.copy())
            fixture.root = Path(tmp)
            with contextlib.redirect_stdout(io.StringIO()):
                with self.assertRaisesRegex(FixtureError, "authentication material"):
                    fixture.run(
                        sys.executable,
                        "-c",
                        "import os; print(os.environ['FIXTURE_VALUE'])",
                        env={"FIXTURE_VALUE": fixture.password},
                        audit=True,
                    )
            log = fixture.commands_log.read_text()
            self.assertNotIn(fixture.password, log)
            self.assertIn("output withheld", log)
            with self.assertRaisesRegex(FixtureError, "authentication material"):
                fixture.check_auth_output(f"config={fixture.store}".encode())

    def test_prompt_input_survives_communication_timeout(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), os.environ.copy())
            fixture.root = Path(tmp)
            with contextlib.redirect_stdout(io.StringIO()):
                result = fixture.run(
                    sys.executable,
                    "-c",
                    "import sys,time; time.sleep(.4); print(sys.stdin.readline().strip())",
                    input_text="n\n",
                )
            self.assertEqual(result.stdout, "n\n")

    def test_isolation(self):
        inherited = {
            "HOME": "/runner/home",
            "XDG_CONFIG_HOME": "/runner/config",
            "XDG_DATA_HOME": "/runner/data",
            "XDG_RUNTIME_DIR": "/runner/run",
            "XDG_STATE_HOME": "/runner/state",
            "PATH": "/usr/bin:/bin",
            "CONTAINERS_STORAGE_CONF": "/runner/storage.conf",
            "GIT_CONFIG_GLOBAL": "/runner/gitconfig",
            "GIT_CONFIG_COUNT": "1",
            "GIT_CONFIG_KEY_0": "credential.helper",
            "GIT_CONFIG_VALUE_0": "secret-helper",
            "GIT_SSH_COMMAND": "bad-ssh",
            "GIT_SSL_NO_VERIFY": "true",
            "SSH_AUTH_SOCK": "/runner/agent",
            "SSH_ASKPASS": "bad-askpass",
            "GIT_ASKPASS": "bad-askpass",
            "JAILBOX_CONFIG_GIT_RELAY": "hold",
            "JAILBOX_INSTALL_DIR": "/runner/install",
            "HTTPS_PROXY": "http://runner-proxy",
            "NETRC": "/runner/netrc",
            "REGISTRY_AUTH_FILE": "/runner/auth.json",
            "CONTAINER_HOST": "ssh://remote",
            "JAILBOX_TEST_RUN_DIR": "/runner/logs",
            "GITHUB_TOKEN": "secret-token",
        }
        root = Path("/fixture")
        env = isolated_environment(inherited, root)
        self.assertEqual(env["HOME"], "/fixture/home")
        self.assertEqual(env["XDG_STATE_HOME"], "/fixture/state")
        self.assertEqual(env["GIT_CONFIG_GLOBAL"], "/fixture/gitconfig")
        self.assertEqual(env["GIT_CONFIG_NOSYSTEM"], "1")
        self.assertEqual(env["GIT_TERMINAL_PROMPT"], "0")
        self.assertEqual(env["SSH_AUTH_SOCK"], "/fixture/agent/socket")
        self.assertEqual(env["JAILBOX_INSTALL_DIR"], "/fixture/install/jailbox")
        self.assertEqual(env["PATH"], "/fixture/bin:/usr/bin:/bin")
        self.assertEqual(env["JAILBOX_TEST_RUN_DIR"], "/runner/logs")
        podman = podman_environment(inherited)
        for key in (
            "HOME",
            "XDG_CONFIG_HOME",
            "XDG_DATA_HOME",
            "XDG_RUNTIME_DIR",
            "CONTAINERS_STORAGE_CONF",
        ):
            self.assertEqual(podman[key], inherited[key])
        for key in (
            "GIT_CONFIG_COUNT",
            "GIT_CONFIG_KEY_0",
            "GIT_CONFIG_VALUE_0",
            "GIT_SSH_COMMAND",
            "GIT_SSL_NO_VERIFY",
            "JAILBOX_CONFIG_GIT_RELAY",
            "HTTPS_PROXY",
            "NETRC",
            "REGISTRY_AUTH_FILE",
            "CONTAINER_HOST",
            "GITHUB_TOKEN",
            "GIT_ASKPASS",
            "SSH_ASKPASS",
        ):
            self.assertNotIn(key, env)
            self.assertNotIn(key, podman)
        for key in ("GIT_CONFIG_GLOBAL", "SSH_AUTH_SOCK", "JAILBOX_INSTALL_DIR", "SSH_ASKPASS"):
            self.assertNotIn(key, podman)

    def test_permissions(self):
        with tempfile.TemporaryDirectory() as tmp:
            for mask in (0o022, 0o002):
                previous = os.umask(mask)
                try:
                    root = directory(Path(tmp) / str(mask))
                    config = directory(root / "public", 0o755)
                    key = write_file(root / "key", "dummy")
                    public = write_file(config / "authorized_keys", "dummy", 0o644)
                    for path, mode in (
                        (root, 0o700),
                        (config, 0o755),
                        (key, 0o600),
                        (public, 0o644),
                    ):
                        self.assertEqual(path.stat().st_mode & 0o777, mode)
                finally:
                    os.umask(previous)

    def test_existing_resource_is_not_recorded_or_removed(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), {})
            fixture.exists = Mock(return_value=True)
            fixture.record = Mock()
            with self.assertRaises(FixtureError):
                fixture.reserve("container", "pre-existing", fixture.resources)
            self.assertEqual(fixture.resources, [])
            fixture.record.assert_not_called()

    def test_cleanup_order_and_failure(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), {})
            fixture.root = directory(Path(tmp) / "fixture")
            fixture.root_created = True
            fixture.store = write_file(fixture.root / "credentials", "dummy")
            fixture.ledger = write_file(Path(tmp) / "ledger", "recorded resources")
            project = directory(fixture.root / "project")
            fixture.projects = [(project, [("container", "sandbox")])]
            fixture.resources = [("network", "net"), ("container", "server")]
            fixture.server_names = ["server"]
            existing = {"sandbox", "server", "net", "unrelated"}
            commands = []

            def jailbox(path, *args, **kwargs):
                commands.append(("jailbox", *args))
                self.assertEqual(path, project)
                self.assertIn("server", existing)
                existing.remove("sandbox")

            def podman(*args, **kwargs):
                commands.append(args)
                if args == ("rm", "-f", "--time", "0", "server"):
                    existing.remove("server")
                if args == ("network", "rm", "net"):
                    self.assertNotIn("server", existing)
                    raise FixtureError("simulated network removal failure")

            fixture.jailbox = jailbox
            fixture.podman = podman
            fixture.exists = lambda kind, name: name in existing
            fixture.log = Mock()
            self.assertFalse(fixture.cleanup(failed=True))
            self.assertEqual(
                commands,
                [
                    ("logs", "server"),
                    ("jailbox", "--clean"),
                    ("rm", "-f", "--time", "0", "server"),
                    ("network", "rm", "net"),
                ],
            )
            self.assertEqual(existing, {"net", "unrelated"})
            self.assertTrue(fixture.ledger.exists())
            self.assertTrue(fixture.root.exists())
            self.assertFalse(fixture.store.exists())

    def test_original_interruption_survives_cleanup_failure(self):
        fixture = Mock(interruption=signal.SIGTERM)
        fixture.setup.side_effect = Interrupted(signal.SIGTERM)
        fixture.cleanup.side_effect = FixtureError("cleanup failed too")
        self.assertEqual(run_fixture(fixture, False), 143)
        fixture.cleanup.assert_called_once_with(True)

    def test_shards_run_the_expected_cases(self):
        # Written out rather than read from relay.CASES, so that a dropped, repeated
        # or misplaced case fails here.
        first = [
            "smoke",
            "exercise_permissions_hooks",
            "exercise_project_config",
            "exercise_review_cleanup",
            "exercise_retained",
            "exercise_cancellation",
            "exercise_empty_uninstall",
        ]
        second = [
            "exercise_checks",
            "exercise_collision",
            "exercise_push_rules",
            "exercise_remotes",
            "exercise_review",
            "exercise_uninstall",
        ]
        setup = 3
        for shard, expected in (("", first + second), ("1/2", first), ("2/2", second)):
            calls = []

            def record(_name, function):
                calls.append(function)
                return f"{getattr(function, 'func', function)} result"

            fixture = Mock(interruption=None)
            fixture.case.side_effect = record
            with self.subTest(shard=shard):
                self.assertEqual(run_fixture(fixture, False, relay.selected_cases(shard)), 0)
                cases = calls[setup:]
                self.assertEqual([case.func.__name__ for case in cases], expected)
                for case in cases:
                    arguments = (fixture,)
                    if case.func.__name__ == "exercise_uninstall":
                        needed = (relay.exercise_remotes, relay.exercise_review)
                        arguments += (tuple(f"{exercise} result" for exercise in needed),)
                    self.assertEqual(case.args, arguments)

    def test_unknown_shards_are_rejected(self):
        for value in ("0/2", "3/2", "1/3", "2", "1/2 "):
            with self.subTest(value=value), self.assertRaises(ValueError):
                relay.selected_cases(value)

    def test_uninstall_requires_exactly_the_expected_registrations(self):
        listing = '  "jailbox" in "/kept"\nRemove them? [y/N] '
        kept = (Mock(project="/kept"),)
        unreadable = 'Notice: could not read Git relay state in "/state".\n'
        unremoved = (
            "Warning: could not remove the Git remotes jailbox registered in host repositories.\n"
        )
        with tempfile.TemporaryDirectory() as tmp:
            for cases, output, accepted in (
                ((), "jailbox uninstalled", True),
                ((), listing, False),
                ((), unreadable + "jailbox uninstalled", False),
                ((), unremoved + "jailbox uninstalled", False),
                (kept, unreadable + listing, False),
                (kept, listing, True),
                (kept, "jailbox uninstalled", False),
                (kept, '  "jailbox" in "/leaked"\n' + listing, False),
            ):
                fixture = Mock(root=Path(tmp))
                fixture.run.return_value = CompletedProcess([], 0, output, "")
                with self.subTest(cases=len(cases), output=output):
                    if accepted:
                        uninstall(fixture, cases, "n")
                    else:
                        with self.assertRaises(FixtureError):
                            uninstall(fixture, cases, "n")

    def test_wrapper_build_keeps_disposable_module_cache_removable(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), {"GOFLAGS": "-x", "GOMODCACHE": "/runner/modules"})
            with patch.object(fixture, "run") as run:
                fixture.prepare()
            wrapper, *servers = run.call_args_list
            self.assertEqual(Path(wrapper.args[1]).name, "wrapper_images.py")
            build = wrapper.kwargs["env"]
            self.assertEqual(build["HOME"], str(fixture.root / "home"))
            self.assertNotIn("GOMODCACHE", build)
            self.assertEqual(build["GOFLAGS"], "-modcacherw")
            self.assertNotIn("GOFLAGS", fixture.env)
            for server in servers:
                self.assertNotIn("GOFLAGS", server.kwargs.get("env", fixture.env))

    def test_successful_cleanup_removes_private_directory_and_ledger(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), {})
            fixture.root = directory(Path(tmp) / "fixture")
            fixture.root_created = True
            fixture.store = write_file(fixture.root / "credentials", "dummy")
            fixture.ledger = write_file(Path(tmp) / "ledger", "recorded resources")
            self.assertTrue(fixture.cleanup(failed=False))
            self.assertFalse(fixture.root.exists())
            self.assertFalse(fixture.ledger.exists())

    def test_log_redacts_fixture_credentials(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), {})
            with contextlib.redirect_stdout(io.StringIO()):
                fixture.log(
                    f"password={fixture.password}\n-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----"
                )
            output = fixture.commands_log.read_text()
            self.assertNotIn(fixture.password, output)
            self.assertNotIn("secret", output)
            self.assertIn("[credential redacted]", output)

    def test_binary_command_output_is_not_decoded_or_logged(self):
        with tempfile.TemporaryDirectory() as tmp:
            fixture = RelayFixture(Path(tmp), os.environ.copy())
            fixture.root = Path(tmp)
            data = bytes([0, 255, 128, 10])
            with contextlib.redirect_stdout(io.StringIO()):
                result = fixture.run(
                    sys.executable,
                    "-c",
                    "import os; os.write(1, bytes([0, 255, 128, 10]))",
                    binary=True,
                )
            self.assertEqual(result.stdout, data)
            self.assertIn("stdout: 4 bytes, SHA-256", fixture.commands_log.read_text())
            self.assertNotIn("\x00", fixture.commands_log.read_text())

    def test_worktree_observation_detects_changes_without_status_changes(self):
        with tempfile.TemporaryDirectory() as tmp:
            project = Path(tmp)
            untracked = write_file(project / "untracked", "first")
            before = worktree_snapshot(project)
            write_file(untracked, "second")
            after = worktree_snapshot(project)
            with self.assertRaisesRegex(FixtureError, "worktree"):
                same_host({"worktree": before}, {"worktree": after})

    def test_terminal_uses_only_supplied_environment(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            command = [
                sys.executable,
                "-c",
                "import os; print(os.environ.get('HOME')); print(os.environ.get('GIT_CONFIG_GLOBAL')); print(os.environ.get('SSH_AUTH_SOCK'))",
            ]
            env = {"HOME": "/fixture/home", "GIT_CONFIG_GLOBAL": "/fixture/gitconfig"}
            with patch.dict(os.environ, SSH_AUTH_SOCK="/runner/agent"):
                with Terminal(command, root, root / "terminal", env=env) as terminal:
                    terminal.finish(0)
                    self.assertIn(b"/fixture/home", terminal.data)
                    self.assertIn(b"/fixture/gitconfig", terminal.data)
                    self.assertNotIn(b"/runner/agent", terminal.data)


if __name__ == "__main__":
    unittest.main()
