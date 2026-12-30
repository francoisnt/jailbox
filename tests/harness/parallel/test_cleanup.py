"""Check cleanup decisions against an independent inventory and real kernel locks."""

import fcntl
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import resource_ledger as ledger
from project_identity import prefix


class Cleanup(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        env = patch.dict(os.environ, JAILBOX_TEST_LEDGER_DIR=str(self.root))
        env.start()
        self.addCleanup(env.stop)
        self.path = ledger.begin("unit")
        self.existing = set()
        self.stuck = set()
        self.errors = set()
        self.removed = []
        engine = patch.object(ledger, "podman", side_effect=self.engine)
        engine.start()
        self.addCleanup(engine.stop)

    def engine(self, lock, *command):
        args = ["podman", *command]
        self.assertFalse(lock.closed)
        with (self.root / ".cleanup.lock").open("a") as lock:
            with self.assertRaises(BlockingIOError):
                fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        if args[2] == "exists":
            _, kind, _, name = args
            code = 125 if kind in self.errors else int((kind, name) not in self.existing)
        else:
            kind = {
                ("rm", "-f"): "container",
                ("volume", "rm", "-f"): "volume",
                ("network", "rm", "-f"): "network",
                ("rmi", "-f"): "image",
            }[tuple(args[1:-1])]
            entry = (kind, args[-1])
            self.removed.append(entry)
            if entry not in self.stuck:
                self.existing.discard(entry)
            code = 0
        return code

    def test_inventory(self):
        for base in ("/tmp", "/private/tmp"):
            for tag in ("editor", "e2e"):
                path = Path(base) / f"jailbox-{tag}-fixture/project"
                name = prefix(path)
                self.assertEqual(
                    ledger.project_resources(path),
                    [
                        ("container", name),
                        ("container", name + "-proxy"),
                        ("volume", name + "-home"),
                        ("network", name + "-net"),
                        ("network", name + "-net-internal"),
                        ("network", name + "-net-external"),
                        ("image", name + "-proxy"),
                        ("image", name + "-image"),
                        ("image", name + "-dev"),
                    ],
                )
            with self.assertRaises(ValueError):
                ledger.project_resources(Path(base) / "unrelated/project")
        for entry in (("pod", "test"), ("container", "a b"), ("image", ""), ("volume", "--all")):
            with self.assertRaises(ValueError):
                ledger.record(self.path, [entry])

    def test_order_and_scope(self):
        entries = ledger.project_resources("/tmp/jailbox-e2e-test")
        protected = {
            ("image", "jailbox-wrapper-debian"),
            ("image", "jailbox-test-debian"),
            ("container", "jailbox-real"),
            ("network", "old-debris"),
        }
        for selected in (entries, [entries[1]], [entries[6]]):
            path = ledger.begin("editor")
            self.existing = set(selected) | protected
            self.removed.clear()
            ledger.record(path, entries + entries)
            ledger.sweep(path, runner=os.getpid())
            self.assertEqual(self.removed, selected)
            self.assertEqual(self.existing, protected)
            self.assertFalse(path.exists())

    def test_retry_after_fixture_deleted(self):
        entries = ledger.project_resources("/tmp/jailbox-editor-deleted")
        ledger.record(self.path, entries)
        self.existing = set(entries)
        self.stuck = {entries[1], entries[2]}
        self.errors = {"image"}
        header = self.path.read_text().splitlines()[0]
        ledger.sweep(self.path, runner=os.getpid())
        lines = self.path.read_text().splitlines()
        self.assertEqual(lines[0], header)
        self.assertCountEqual(
            lines[1:], [" ".join(x) for x in [entries[1], entries[2], *entries[-3:]]]
        )
        self.assertFalse(any(kind == "image" for kind, _ in self.removed))
        self.errors.clear()
        self.stuck.clear()
        ledger.sweep(self.path, runner=os.getpid())
        self.assertFalse(self.existing or self.path.exists())

    def test_pruning(self):
        entries = [("volume", "fixture-home"), ("container", "fixture-seed")]
        for header, preserve in [
            ("run 41 11 now", True),
            ("run 41 10 now", False),
            ("run 41 11 previous", False),
            ("run 42 12 now", False),
            ("run 42 unknown now", True),
            ("run 42 12 unknown", True),
            ("run 42 now", True),
            ("run ../42 12 now", True),
            ("run 42 12 now\nowner 43 13", False),
            ("run 42 12 now\nowner 43 13\nowner 41 11", True),
            ("run 42 12 now\nowner 43 unknown", True),
            ("run 42 12 now\nowner 43", True),
        ]:
            with (
                self.subTest(header=header),
                patch.object(ledger, "boot_id", return_value="now"),
                patch.object(ledger, "identity", side_effect={os.getpid(): "99", 41: "11"}.get),
            ):
                self.path.write_text(header + "\n")
                ledger.record(self.path, entries)
                self.existing = set(entries)
                ledger.prune(self.root)
                self.assertEqual(self.path.exists(), preserve)
                self.assertEqual(self.existing, set(entries) if preserve else set())

    def test_uncertainty(self):
        for failure in (OSError(), ValueError(), IndexError(), None):
            with patch.object(ledger, "identity", side_effect=failure, return_value=None):
                ledger.prune(self.root)
                self.assertTrue(self.path.exists())
        with patch.object(ledger, "boot_id", return_value=None):
            ledger.prune(self.root)
            self.assertTrue(self.path.exists())

    def test_late_registration(self):
        self.path.write_text("run 42 12 now\ncontainer fixture\n")

        def observe(pid):
            if pid == os.getpid():
                return "99"
            ledger.append(self.path, b"owner 41 11\n")
            return None

        with (
            patch.object(ledger, "boot_id", return_value="now"),
            patch.object(ledger, "identity", side_effect=observe),
        ):
            ledger.prune(self.root)
        self.assertTrue(self.path.exists())
        self.assertFalse(self.removed)

    def test_scan(self):
        lines = [f"run {os.getpid()} 1 boot", *(f"owner {pid} 1" for pid in range(200, 300))]
        with (
            patch.object(ledger, "boot_id", return_value="boot") as boot,
            patch.object(ledger, "identity", side_effect=["99"] + [None] * 100) as observe,
        ):
            self.assertTrue(ledger.ended(lines, runner=os.getpid()))
            self.assertEqual(observe.call_count, 101)
            boot.assert_called_once()

    def test_concurrent_prune_preserves_failed_removal(self):
        header = "run 42 12 previous\n"
        self.path.write_text(header + "container done\nvolume retained\n")
        self.existing.update({("container", "done"), ("volume", "retained")})
        self.stuck.add(("volume", "retained"))

        def collide(lock, *command):
            # Start the other pruner inside the first removal, while both
            # entries are still visible. It must never reach the engine.
            if command == ("rm", "-f", "done"):
                other = subprocess.run(
                    [
                        sys.executable,
                        "-B",
                        "-c",
                        "import sys, resource_ledger as ledger; from unittest.mock import Mock; "
                        "ledger.podman=Mock(); ledger.prune(ledger.Path(sys.argv[1])); "
                        "ledger.podman.assert_not_called()",
                        self.root,
                    ],
                    cwd=Path(ledger.__file__).parent,
                    capture_output=True,
                    text=True,
                    timeout=10,
                )
                self.assertEqual(other.returncode, 0, other.stderr)
                self.assertIn("Could not lock cleanup", other.stderr)
            return self.engine(lock, *command)

        with patch.object(ledger, "podman", side_effect=collide):
            ledger.prune(self.root)
        self.assertEqual(self.removed, [("container", "done"), ("volume", "retained")])
        self.assertEqual(self.path.read_text(), header + "volume retained\n")
        self.stuck.clear()
        ledger.prune(self.root)
        self.assertFalse(self.path.exists() or self.existing)
        self.assertEqual(self.removed.count(("container", "done")), 1)

    def test_kernel_lock(self):
        self.path.write_text("run 42 12 previous\ncontainer fixture\n")
        self.existing.add(("container", "fixture"))
        with (self.root / ".cleanup.lock").open("a") as lock:
            fcntl.flock(lock, fcntl.LOCK_EX)
            child = subprocess.Popen(
                [sys.executable, "-c", "import sys; sys.stdin.read()"],
                stdin=subprocess.PIPE,
                pass_fds=(lock.fileno(),),
            )
        with child:
            try:
                ledger.prune(self.root)
                self.assertTrue(self.path.exists())
                self.assertFalse(self.removed)
            finally:
                child.communicate(timeout=5)
        ledger.prune(self.root)
        self.assertFalse(self.path.exists())
        self.assertEqual(self.removed, [("container", "fixture")])

    def test_registration(self):
        with subprocess.Popen(["sleep", "30"], preexec_fn=ledger.registration(self.path)) as worker:
            try:
                self.assertIn(f"owner {worker.pid} ", self.path.read_text())
                with self.assertRaisesRegex(AssertionError, "active"):
                    ledger.sweep(self.path, runner=os.getpid())
            finally:
                worker.terminate()
        ledger.sweep(self.path, runner=os.getpid())
        self.assertFalse(self.path.exists())
        marker = self.root / "ran"
        with self.assertRaises(subprocess.SubprocessError):
            subprocess.Popen(["touch", marker], preexec_fn=ledger.registration(self.path))
        self.assertFalse(marker.exists() or self.path.exists())


if __name__ == "__main__":
    unittest.main()
