from pathlib import Path
import sys
import unittest
from unittest.mock import patch, Mock
import tempfile

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
import shutil
from lifecycle import rows
from lifecycle.contracts import ROWS
from lifecycle.worker import Worker


class Recovery(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name)

    def attempt(self, key, damage="", selected=True):
        path = self.root / (key + damage)
        path.mkdir()
        f = Worker(path, path, path / "ledger")
        self.f = f
        f.selected = {("ssh-mode", "up"), ("ssh-client-pair", "up")} if selected else set()
        f.case = path / (key + ".up")
        f.case.mkdir()
        f.unrelated = True

        def construct(*args):
            f.generation.mkdir(parents=True)
            (f.state / "unrelated").write_text("unrelated runtime content\n")
            if damage == "missing-initial-home":
                (f.case / "home-labels-before").write_text("false\n")

        f.construct = construct

        def exists(kind, name):
            if kind == "container":
                return damage == "container"
            if kind == "volume":
                return damage != "missing-initial-home"
            return kind == "image"

        f.exists = exists

        def command(cmd, success=True):
            if cmd == "up" and not success:
                return Mock(stdout="run jailbox stop")
            if cmd == "stop":
                shutil.rmtree(f.generation)
                if damage == "unrelated":
                    (f.state / "unrelated").unlink()
                if ":" in damage:
                    kind, leftover = damage.split(":")
                    target = f.state / leftover
                    if kind == "file":
                        target.touch()
                    elif kind == "directory":
                        target.mkdir()
                    else:
                        target.symlink_to("missing")

        f.expect = Mock(side_effect=command)
        f.marker = Mock(side_effect=ValueError if damage == "home" else None)
        f.run = Mock(
            side_effect=[
                Mock(stdout=b"false"),
                OSError
                if damage == "inspection"
                else Mock(stdout=b"bad" if damage == "labels" else b"false"),
            ]
        )
        with (
            patch.object(rows, "snapshot", return_value=b"unchanged"),
            patch.object(rows, "observe") as observed,
            patch.object(rows, "service") as service,
        ):
            rows.run_row(f, next(r for r in ROWS if r.key == key), "up", f.selected)
        return observed, service

    def test_shared(self):
        observed, service = self.attempt("ssh-fifo")
        self.assertEqual([c.args[0] for c in self.f.expect.call_args_list], ["up", "stop"])
        observed.assert_called_with(self.f, "repaired", "stopped", "refuse")
        service.assert_not_called()
        self.assertEqual(
            (self.f.log / "recovery-coverage").read_text(), "ssh-fifo.up|ssh-mode.up\n"
        )
        observed, service = self.attempt("ssh-mode")
        self.assertEqual([c.args[0] for c in self.f.expect.call_args_list], ["up", "stop", "up"])
        observed.assert_called_with(
            self.f, "recovered", "running", "allow", row="ssh-mode", command="up"
        )
        service.assert_called_once()
        with self.assertRaisesRegex(AssertionError, "representative"):
            self.attempt("ssh-symlink", selected=False)

    def test_damage(self):
        for damage in (
            "container",
            "home",
            "labels",
            "unrelated",
            "inspection",
            "missing-initial-home",
        ):
            with self.assertRaises((AssertionError, OSError, ValueError)):
                self.attempt("ssh-pin", damage)
            self.assertFalse((self.f.log / "recovery-coverage").exists())
        self.f.expect.assert_not_called()
        for leftover in (
            "ssh-generation",
            ".ssh-generation.interrupted",
            "key",
            "key.pub",
            "known_hosts",
            "known_hosts.old",
            "ssh_config",
            "sshd-runtime",
        ):
            for kind in ("file", "directory", "link"):
                with self.assertRaisesRegex(AssertionError, "SSH material survived cleanup"):
                    self.attempt("ssh-pin", kind + ":" + leftover)
                self.assertFalse((self.f.log / "recovery-coverage").exists())

    def test_reset(self):
        f = Worker(self.root, self.root, self.root / "ledger")
        f.state.mkdir(parents=True)
        f.portal.mkdir(parents=True)
        (f.fixture / "saved-key").touch()
        resources = {
            ("container", f.dev),
            ("container", f.proxy),
            ("volume", f.volume),
            ("network", f.extra),
            *(("network", name) for name in f.networks),
        }
        retained = {
            ("image", f.proxy),
            ("image", f.dev + "-image"),
            ("container", "peer"),
            ("volume", "peer-home"),
        }
        resources.update(retained)
        f.exists = lambda *pair: pair in resources

        def engine(*args):
            if args[0] == "unshare":
                for target in args[4:]:
                    shutil.rmtree(target)
            else:
                resources.remove(("container" if args[0] == "rm" else args[0], args[2]))

        f.podman = engine
        f.git = Mock(side_effect=["origin\njailbox", ""])
        f.reset()
        f.git.assert_called_with("remote", "remove", "jailbox")
        self.assertFalse(
            f.state.exists() or f.portal.exists() or (f.fixture / "saved-key").exists()
        )
        self.assertEqual(resources, retained)


if __name__ == "__main__":
    unittest.main()
