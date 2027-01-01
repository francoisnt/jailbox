"""Exercise portal ownership, access and recovery through both commands."""

import os
from pathlib import Path
import sys
import unittest

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_case import FaultMachine
from project_identity import prefix, seed_identity


class Portal(FaultMachine):
    def setUp(self):
        super().setUp()
        self.portals = self.state / "jailbox/portals"
        self.path = self.portals / self.name
        self.record = self.generation.parent / "project-identity"

    def test_commands(self):
        for cli in self.core, self.frontend:
            result = self.command(cli, "portal", status=3)
            self.assertIn(b"Launch jailbox first", result.stderr)
            self.assertFalse(result.stdout or self.state.exists())
        self.up()
        self.assertEqual(self.path.stat().st_mode & 0o777, 0o700)
        self.assertEqual(self.portals.stat().st_mode & 0o777, 0o700)
        opened = self.root / "opened"
        opener = self.root / "bin" / ("open" if sys.platform == "darwin" else "xdg-open")
        opener.write_text('#!/bin/sh\nprintf "%s\\n" "$@" > "$OPENED"\nexit "$OPEN_STATUS"\n')
        opener.chmod(0o700)
        self.env.update(OPENED=str(opened), OPEN_STATUS="0", DISPLAY="", WAYLAND_DISPLAY="")
        expected = os.fsencode(self.path) + b"\n"
        self.assertEqual(self.launch("portal").stdout, expected)
        if sys.platform != "darwin":
            self.assertEqual(self.command(self.frontend, "portal").stdout, expected)
        self.assertFalse(opened.exists())
        for action, code in (("stop", "0"), ("reset", "1")):
            self.launch(action)
            self.env.update(DISPLAY=":1", OPEN_STATUS=code)
            result = self.command(self.frontend, "portal")
            self.assertEqual(result.stdout, expected)
            self.assertEqual(opened.read_bytes(), expected)
            opened.unlink()
        self.launch("--clean")
        self.assertFalse(self.path.exists())

    def test_keep_and_delete(self):
        self.up()
        saved = self.path / "report"
        saved.write_text("kept")
        target = self.root / "private"
        target.write_text("private")
        (self.path / "link").symlink_to(target)
        self.launch("stop")
        result = self.command(self.frontend, "reset", data=b"yes\n")
        self.assertIn(b"Keep the sandbox Git clone and portal", result.stderr)
        self.assertEqual(saved.read_text(), "kept")
        before = self.snapshot()
        result = self.command(self.frontend, "--clean", data=b"n\n", status=1)
        self.assertIn(b"portal contains files", result.stderr)
        self.assertIn(os.fsencode(self.path), result.stderr)
        self.assertEqual(self.snapshot(), before)
        self.command(self.frontend, "--clean", data=b"yes\n")
        self.assertFalse(self.path.exists())
        self.assertEqual(target.read_text(), "private")

    def test_preserved_copy_mode(self):
        self.up()
        self.path.chmod(0o755)
        self.launch("connection-info")
        self.up()
        self.launch("stop")
        self.up()
        self.assertEqual(self.path.stat().st_mode & 0o777, 0o755)

    def test_read_only_tree(self):
        self.up()
        folder = self.path / "cache"
        folder.mkdir()
        (folder / "file").touch()
        folder.chmod(0o555)
        try:
            self.launch("--clean")
            self.assertFalse(self.path.exists())
        finally:
            if folder.exists():
                folder.chmod(0o700)

    @unittest.skipIf(os.geteuid() == 0, "root can list mode 000 directories")
    def test_unreadable_portal(self):
        self.path.mkdir(parents=True, mode=0o700)
        self.portals.chmod(0o700)
        outside = self.root / "outside"
        outside.mkdir()
        outside.chmod(0o755)
        target = outside / "private"
        target.write_text("kept")
        target.chmod(0o400)
        hidden = self.path / "hidden"
        hidden.mkdir()
        (hidden / "link").symlink_to(outside)
        os.link(target, hidden / "hardlink")
        hidden.chmod(0)
        self.path.chmod(0)
        try:
            self.assertIn(b"terminal", self.launch("project-check", status=1).stderr)
            refused = self.command(self.frontend, "--clean", data=b"n\n", status=1)
            self.assertIn(b"Cannot list the portal", refused.stderr)
            self.assertIn(os.fsencode(self.path), refused.stderr)
            self.assertEqual(self.path.stat().st_mode & 0o777, 0)
            self.command(self.frontend, "--clean", data=b"yes\n")
            self.assertFalse(self.path.exists())
            self.assertEqual(outside.stat().st_mode & 0o777, 0o755)
            self.assertEqual(target.stat().st_mode & 0o777, 0o400)
            self.assertEqual(target.read_text(), "kept")
        finally:
            for path in (self.path, hidden):
                if path.exists():
                    path.chmod(0o700)

    def test_replacement(self):
        self.up()
        original = self.root / "saved"
        self.path.rename(original)
        for replacement in ("missing", "directory", "link"):
            if replacement == "directory":
                self.path.mkdir(mode=0o700)
            if replacement == "link":
                self.path.rmdir()
                self.path.symlink_to(original)
            for operation in ("up", "connection-info"):
                error = self.launch(operation, status=1).stderr
                self.assertIn(b"portal", error)
                self.assertIn(b"jailbox stop", error)
        self.launch("stop")
        (original / "file").touch()
        self.refuse_up("portal")
        self.launch("portal", status=3)
        self.command(self.frontend, "--clean", data=b"yes\n")
        self.assertFalse(self.path.is_symlink())
        self.assertTrue((original / "file").exists())

    def test_replaced_folder_cleanup(self):
        self.up()
        self.launch("stop")
        self.path.rmdir()
        self.path.mkdir(mode=0o755)
        (self.path / "replacement").touch()
        self.launch("--clean")
        self.assertFalse(self.path.exists())

    def test_nested_project(self):
        self.up()
        nested = self.path / "nested"
        nested.mkdir()
        (nested / "jailbox.conf").write_text("GIT_RELAY=direct\n")
        alias = self.root / "alias"
        alias.symlink_to(nested)
        before = self.snapshot()
        for cwd in nested, alias:
            for cli, command in ((self.frontend, "--no-editor"), (self.core, "up")):
                result = self.command(cli, command, cwd=cwd, status=1)
                self.assertIn(b"inside jailbox runtime state", result.stderr)
                self.assertNotIn(b"[y/N]", result.stderr)
        self.assertEqual(self.snapshot(), before)

    def test_names(self):
        self.up()
        self.launch("stop")
        for name in ("project", "Å ♥ '$(false): test"):
            other = self.root / "other" / name
            other.mkdir(parents=True)
            self.launch("portal", cwd=other, status=3)
            path = self.portals / prefix(other)
            path.mkdir(mode=0o700)
            self.assertEqual(self.launch("portal", cwd=other).stdout, os.fsencode(path) + b"\n")
            self.launch("--clean", cwd=other)
            self.assertTrue(self.path.is_dir())
            self.assertFalse(path.exists())

    def test_missing_record(self):
        self.path.mkdir(parents=True, mode=0o700)
        self.portals.chmod(0o700)
        self.assertTrue(self.launch("project-check").stdout.startswith(b"ok "))
        (self.path / ".saved").touch()
        self.refuse_up("cannot verify")
        self.assertIn(b"terminal", self.launch("project-check", status=1).stderr)
        self.launch("--clean")
        self.assertFalse(self.path.exists())

    def test_interrupted_cleanup(self):
        events = self.root / "events"
        for mode in ("before", "after"):
            seed_identity(self.record.parent, self.launch("project-check"))
            self.path.mkdir(parents=True, mode=0o700)
            self.portals.chmod(0o700)
            (self.path / "saved").touch()
            events.write_text("")
            result = self.launch(
                "--clean",
                status=1,
                env=dict(
                    CONVERGENCE_IMAGE_MISSING="true",
                    LIFECYCLE_EVENTS=str(events),
                    LIFECYCLE_FAULT_AT="1",
                    LIFECYCLE_FAULT_MODE=mode,
                ),
            )
            self.assertIn(b"interruption at portal-removal", result.stderr)
            self.assertEqual((self.path / "saved").exists(), mode == "before")
            self.assertTrue(self.record.exists())
            self.project.rename(self.root / mode)
            self.project.mkdir()
            self.refuse_up("cannot verify")
            self.launch("--clean")
            self.assertFalse(self.path.exists() or self.record.exists())


if __name__ == "__main__":
    unittest.main()
