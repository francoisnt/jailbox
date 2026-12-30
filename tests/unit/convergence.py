from pathlib import Path
import sys
import unittest
import re
import shutil

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import FaultMachine


class Convergence(FaultMachine):
    def reset_log(self):
        self.log.write_bytes(b"")

    def no_actions(self, pattern):
        self.assertNotRegex(self.log.read_text(), f"(?m)^({pattern})")

    def refusal(self, diagnostic, **env):
        before = self.snapshot()
        self.reset_log()
        result = self.refuse_up(diagnostic, **env)
        self.assert_unchanged(before)
        return result.stderr.decode()

    def keys(self):
        return {p: p.read_bytes() for p in self.generation.rglob("*") if p.is_file()}

    def sync_retry(self, message):
        before = self.snapshot()
        for fail in (True, False):
            self.reset_log()
            if fail:
                result = self.refuse_up(message, CONVERGENCE_MANAGED_SETTINGS_FAILURE="true")
                self.assertIn(b"sandbox convergence failed", result.stderr)
                self.assertNotIn(b"jailbox --clean", result.stderr)
            else:
                self.up()
            self.assertIn("sync", self.log.read_text().splitlines())
            self.assertEqual(before, self.snapshot())
            self.no_actions("run|start|stop|rm|network create|volume create")

    def test_relay_lock_preflight(self):
        lock = self.generation.parent / "git-relay/transfers.lock"
        lock.mkdir(parents=True)
        for path in (lock, *lock.parents):
            if path == self.root:
                break
            path.chmod(0o700)
        self.refuse_up("could not open Git relay cache lock", JAILBOX_CONFIG_GIT_RELAY="off")
        self.no_actions("run|start|volume create")
        self.assertFalse(self.generation.exists())
        lock.rmdir()
        lock.parent.rmdir()

    def test_invalid_protected_paths(self):
        (self.project / "writable/protected").mkdir(parents=True)
        for key, missing in (("WRITABLE_PATHS", "missing-lane"), ("HIDDEN_PATHS", "missing-mask")):
            for value in ("../outside", missing):
                options = {f"JAILBOX_CONFIG_{key}_0": value}
                if key == "WRITABLE_PATHS":
                    options["JAILBOX_CONFIG_READONLY_PATHS_0"] = "writable/protected"
                self.refusal(key, **options)
                self.assertFalse(self.log.read_bytes() or self.generation.exists())

    def test_failed_resource_mutation(self):
        for kind in ("network", "volume"):
            for phase in ("before", "after"):
                self.reset_log()
                error = self.refuse_up(
                    "Run 'jailbox stop'", CONVERGENCE_FAIL_MUTATION=f"{kind}:{phase}"
                )
                self.no_actions("run ")
                self.assertNotIn(b"SSH is up", error.stderr)
                for pattern in ("network.*", "container.*"):
                    self.assertFalse(list(self.engine.glob(pattern)))
                self.assertFalse(self.generation.exists())
                self.launch("--clean")

    def session(self, phase, **env):
        log = self.root / "ssh"
        log.write_bytes(b"")
        self.up(CONVERGENCE_SSH_LOG=str(log), **env)
        self.assertRegex(log.read_text(), rf"(?m)^readiness session {phase} ")
        if phase == "full":
            self.assertNotRegex(log.read_text(), r"(?m)^readiness session launch ")

    def test_pull_and_reuse(self):
        self.session("launch", CONVERGENCE_IMAGE_MISSING="true")
        self.assertIn("pull localhost/convergence", self.log.read_text().splitlines())
        self.assertTrue(self.key.is_file())
        marker = self.engine / "home/marker"
        marker.write_text("retained")
        before = self.snapshot()
        self.reset_log()
        self.session("full")
        self.assertEqual(before, self.snapshot())
        self.no_actions("build|probe|run|start|stop|rm|network create|volume create")

    def test_resume_after_failed_start(self):
        self.up()
        marker = self.engine / "home/marker"
        marker.write_text("retained")
        self.reset_log()
        status = Path(str(self.container) + ".status")
        status.write_text("exited\n")
        before = self.snapshot()
        keys = self.keys()
        result = self.refuse_up(
            "could not start development container", CONVERGENCE_FAIL_START=self.name
        )
        self.assertIn(b"sandbox convergence failed", result.stderr)
        self.assertEqual(before, self.snapshot())
        self.session("launch")
        self.no_actions("build|probe")
        self.assertEqual(keys, self.keys())
        self.assertEqual(marker.read_text(), "retained")

    def test_recreated_network_blocks_resume(self):
        self.up()
        status = Path(str(self.container) + ".status")
        status.write_text("exited\n")
        (self.engine / f"network.{self.name}-net.recreated").touch()
        self.recover_home("network .* was recreated")

    def test_missing_host_key_blocks_reuse(self):
        self.up()
        (self.generation / "known_hosts").unlink()
        self.recover_home("SSH generation.*known_hosts")

    def recover_home(self, diagnostic):
        marker = self.engine / "home/marker"
        marker.write_text("retained")
        known = self.generation / "known_hosts"
        error = self.refusal(diagnostic)
        self.assertRegex(error, "jailbox stop.*jailcore up")
        self.assertIn("preserves the persistent home", error)
        self.assertNotIn("jailbox --clean", error)
        self.launch("stop")
        self.assertTrue(self.volume.is_file())
        self.assertEqual(marker.read_text(), "retained")
        self.up()
        self.no_actions("volume create")
        self.assertTrue(known.read_bytes())
        self.assertEqual(marker.read_text(), "retained")

    def test_runtime_directory_permissions(self):
        self.up()
        before = self.snapshot()
        self.generation.parent.chmod(0o755)
        error = self.refusal("runtime directory.*mode 700")
        self.assertIn("correct its metadata", error)
        self.assertNotIn("jailbox --clean", error)
        self.generation.parent.chmod(0o700)
        self.reset_log()
        self.up()
        self.assertEqual(before, self.snapshot())
        self.no_actions("run|start|stop|rm")

    def test_unsafe_container_properties(self):
        self.up()
        for prop in ("ReadonlyRootfs", "SecurityOpt", "PortBindings", "Mounts", "NetworkSettings"):
            with self.subTest(property=prop):
                self.refusal(
                    "incompatible"
                    if prop == "ReadonlyRootfs"
                    else "incompatible|unsafe authentication",
                    CONVERGENCE_BAD_PROPERTY=prop,
                )

    def test_session_failures(self):
        self.up()
        for failure in (
            "authorized-keys",
            "sockets",
            "mount:0",
            "hardening",
            "proxy-env",
            "direct-route",
            "malformed",
        ):
            with self.subTest(failure=failure):
                self.refusal("refusing sandbox reuse", CONVERGENCE_SESSION_RESULT=failure)

    def test_changed_image_reference(self):
        self.up()
        self.reset_log()
        self.up(CONVERGENCE_IMAGE="a" * 64)
        self.no_actions("build|probe")

    def test_ssh_and_project_write_failures(self):
        self.up()
        self.assertIn(
            "refusing sandbox reuse",
            self.refusal("SSH validation command failed", CONVERGENCE_SSH_FAILURE="true"),
        )
        error = self.refusal(
            "correct host project ownership and permissions",
            CONVERGENCE_SESSION_RESULT="project-write",
        )
        self.assertNotRegex(error, "jailbox stop|jailbox --clean")

    def test_downloader_retry(self):
        self.up()
        self.sync_retry("stale managed downloader settings remain")

    def test_exposed_key(self):
        self.up()
        self.key.chmod(0o644)
        self.refusal("SSH generation")
        self.key.chmod(0o600)

    def test_retention_error_precedence(self):
        self.up()
        self.volume.write_text("corrupt\n")
        self.container.write_text("malformed\n")
        error = self.refusal("corrupt retention metadata")
        self.assertRegex(
            error,
            "Save needed home files first.*run 'jailbox reset'.*permanently deletes all home contents.*preserves the sandbox Git clone.*jailcore up",
        )
        self.assertNotIn("jailbox stop", error)
        error = self.refusal("could not inspect retention", CONVERGENCE_INSPECT_ERROR="volume")
        self.assertNotRegex(error, "jailbox (reset|--clean)|corrupt retention")
        self.launch("--clean")

    def enable_egress(self):
        self.env.update(JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com")

    def test_missing_proxy_containerfile(self):
        self.enable_egress()
        images = self.core.parent / "images"
        original = images.resolve()
        images.unlink()
        shutil.copytree(original, images)
        (images / "Containerfile").unlink()
        self.refuse_up("scripts/build-programs.sh")
        self.assertFalse(self.proxy.exists() or self.container.exists())

    def test_filtered_downloader_retry(self):
        self.enable_egress()
        self.up()
        self.assertRegex(
            self.log.read_text(), r"(?m)^run .* JAILBOX_SSH_PROXY_URL=http://10\.240\.57\.2:8888 "
        )
        self.sync_retry("managed downloader settings are not synchronized")

    def assert_attempts(self, count):
        self.assertEqual(self.log.read_text().splitlines().count("proxy-connect"), count)

    def test_proxy_restart(self):
        self.enable_egress()
        self.up()
        self.restart(self.proxy)

    def test_container_restart_with_live_proxy(self):
        self.enable_egress()
        self.up()
        self.restart(self.container)

    def test_rebuild_missing_proxy(self):
        self.enable_egress()
        self.up()
        self.restart(self.proxy, missing=True)

    def restart(self, resource, *, missing=False):
        if missing:
            resource.unlink()
        else:
            Path(str(resource) + ".status").write_text("exited\n")
        keys = self.keys()
        self.reset_log()
        if resource == self.proxy:
            # A restarted proxy can recover after several failed connection attempts.
            self.up(CONVERGENCE_CONNECT_FAILURES="7")
            self.assert_attempts(8)
        else:
            self.up()
        self.assertEqual(keys, self.keys())
        self.no_actions("stop|rm")
        if missing:
            self.assertEqual(len(re.findall("(?m)^build ", self.log.read_text())), 1)
            self.assertRegex(
                self.log.read_text(), "Containerfile.*tinyproxy|tinyproxy.*Containerfile"
            )
        else:
            self.no_actions("build|probe")

    def test_live_proxy_failure_is_not_retried(self):
        self.enable_egress()
        self.up()
        self.refusal("transport failed", CONVERGENCE_CONNECT_FAILURES="2")
        self.assert_attempts(1)

    def test_retry_exhaustion_retains_rebuilt_proxy(self):
        self.enable_egress()
        self.up()
        self.proxy.unlink()
        self.reset_log()
        error = self.refuse_up("transport failed", CONVERGENCE_CONNECT_FAILURES="99").stderr
        self.assertIn(b"sandbox convergence failed", error)
        self.assertNotIn(b"refusing sandbox reuse", error)
        self.assert_attempts(16)
        self.assertTrue(self.proxy.is_file() and self.key.is_file())
        self.reset_log()
        self.up(CONVERGENCE_PROXY_IMAGE="b" * 64)
        self.no_actions("build|probe")

    def test_proxy_denial_and_upstream_failures(self):
        self.enable_egress()
        self.up()
        self.refusal("allowlist", CONVERGENCE_DENIAL_CODE="502")
        self.refusal("transport failed", CONVERGENCE_DENIAL_TRANSPORT_FAILURE="true")
        result = self.up(CONVERGENCE_UPSTREAM_FAILURE="true")
        self.assertIn(b"Warning: upstream availability", result.stdout + result.stderr)

    def test_orphaned_proxy(self):
        self.enable_egress()
        self.up()
        unrelated = self.generation.parent / "unrelated"
        unrelated.write_text("keep")
        self.container.unlink()
        self.refusal("orphaned")
        self.launch("stop")
        self.assertEqual(unrelated.read_text(), "keep")
        self.up()

    def test_failed_resume_keeps_recreated_proxy(self):
        self.enable_egress()
        self.up()
        self.proxy.unlink()
        Path(str(self.container) + ".status").write_text("exited\n")
        self.reset_log()
        self.refuse_up("Retained container", CONVERGENCE_SSH_FAILURE="true")
        self.assertTrue(self.proxy.is_file() and self.key.is_file())
        self.no_actions("stop|rm")
        self.launch("stop")

    def test_failed_creation_reuses_existing_proxy(self):
        self.enable_egress()
        self.up()
        self.container.unlink()
        shutil.rmtree(self.generation)
        self.refuse_up("Retained container", CONVERGENCE_FAIL_CREATE=self.name)
        self.assertFalse(self.generation.exists())
        self.assertTrue(self.proxy.is_file())
        self.reset_log()
        self.up()
        self.assertEqual(len(re.findall("(?m)^build ", self.log.read_text())), 1)
        self.assertRegex(self.log.read_text(), r"(?m)^build .*Containerfile.wrapper")

    def test_missing_internal_network(self):
        self.enable_egress()
        self.up()
        (self.engine / f"network.{self.name}-net-internal").unlink()
        self.refusal("network is missing")
        self.launch("stop")
        self.up()
        self.launch("stop")

    def test_failed_cleanup_preserves_dependencies(self):
        self.enable_egress()
        self.reset_log()
        self.refuse_up(
            "cleanup could not remove",
            CONVERGENCE_FAIL_CREATE=self.name,
            CONVERGENCE_FAIL_REMOVE=self.name,
        )
        self.assertTrue(self.key.is_file() and self.proxy.is_file())
        self.assertNotIn("rm " + self.name + "-proxy", self.log.read_text())
        self.launch("stop")
        self.up()
        self.launch("stop")

    def test_failed_hardening_rolls_back(self):
        self.enable_egress()
        self.refuse_up("sandbox convergence failed", CONVERGENCE_BAD_PROPERTY="ReadonlyRootfs")
        self.assertFalse(self.container.exists() or self.generation.exists())

    def test_missing_local_build_is_never_pulled(self):
        self.enable_egress()
        file = self.project / "Containerfile"
        file.write_text("FROM localhost/convergence\n")
        file.chmod(0o644)
        self.reset_log()
        self.refuse_up(
            "just-built development image",
            JAILBOX_CONFIG_DEV_IMAGE="",
            CONVERGENCE_IMAGE_MISSING="true",
        )
        self.no_actions("pull ")

    def test_ports(self):
        self.env.update(JAILBOX_CONFIG_EGRESS_ALLOW_0="example.com")
        port = str(49152 + int(self.name[-12:-4], 16) % 16383)
        record = self.generation.parent / "ssh-port"
        config = self.generation / "ssh_config"
        self.up(CONVERGENCE_PORT=port)
        self.assertEqual(record.read_text().strip(), port)
        self.assertIn("    Port " + port, config.read_text().splitlines())
        self.assertTrue(
            (self.generation / "known_hosts").read_text().startswith(f"[localhost]:{port} ")
        )
        self.assertIn(f"-p 127.0.0.1:{port}:2222", self.log.read_text())
        inode = record.stat().st_ino
        self.up()
        self.assertEqual(inode, record.stat().st_ino)
        record.write_text("1024\n")
        self.command("podman", "stop", self.name)
        self.up()
        self.assertEqual(record.read_text().strip(), port)
        self.assertIn("    Port " + port, config.read_text().splitlines())
        self.command("podman", "stop", self.name)
        self.proxy.unlink()
        error = self.refusal(f"local SSH port {port} is in use", CONVERGENCE_PORT_FREE="false")
        self.assertIn(
            "Free the port and launch again to resume this container. Run 'jailbox stop'", error
        )
        self.assertIn("It preserves the persistent home", error)
        self.assertFalse(self.log.read_bytes())
        self.up()
        self.command("podman", "stop", self.name)
        before = self.snapshot()
        self.reset_log()
        self.refuse_up("could not start development container", CONVERGENCE_FAIL_START=self.name)
        self.assertEqual(before, self.snapshot())
        self.assertEqual(self.log.read_text().splitlines(), ["start " + self.name])
        self.launch("stop")
        self.assertEqual(record.read_text().strip(), port)
        calls = self.root / "port-ssh"
        for diagnostic, options in [
            ("address already in use", dict(CONVERGENCE_COLLIDE_PORT="true")),
            (
                "publishes SSH port 50223; expected 50222",
                dict(CONVERGENCE_BAD_PROPERTY="DifferentPort"),
            ),
        ]:
            self.reset_log()
            self.refuse_up(diagnostic, CONVERGENCE_SSH_CALLS=str(calls), **options)
            self.assertFalse(self.generation.exists() or (calls.exists() and calls.read_bytes()))
            self.assertEqual(record.read_text().strip(), port)
            if "CONVERGENCE_COLLIDE_PORT" in options:
                self.assertEqual(len(re.findall("(?m)^run .* --cidfile ", self.log.read_text())), 1)
        record.unlink()
        record.mkdir()
        result = self.up()
        self.assertIn(
            b"Warning: could not store local SSH port 50222", result.stdout + result.stderr
        )
        result = self.launch("connection-info")
        self.assertTrue(result.stdout and not result.stderr)
        self.launch("stop")
        self.assertTrue(record.is_dir() and not self.generation.exists())
        record.rmdir()
        self.up()
        record.unlink()
        self.assertTrue(self.launch("connection-info").stdout)
        record.write_text("50222\n")
        record.chmod(0)
        result = self.launch("connection-info")
        self.assertTrue(result.stdout and not result.stderr)
        self.launch("--clean")
        self.assertFalse(record.exists() or self.generation.exists())
        self.launch("--clean")


if __name__ == "__main__":
    unittest.main()
