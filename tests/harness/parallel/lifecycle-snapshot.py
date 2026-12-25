from pathlib import Path
import sys
import unittest
from unittest.mock import Mock
import tempfile

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
import os
import subprocess
from lifecycle.fixture import Fixture
from lifecycle import filesystem
from lifecycle.observe import snapshot


class Snapshot(unittest.TestCase):
    def test_changes(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            file = root / "with spaces"
            file.write_bytes(b"first")
            file.chmod(0o600)
            link = root / "link"
            link.symlink_to(root)
            os.mkfifo(root / "pipe")

            def read():
                return filesystem.snapshot([root])

            before = read()
            info = file.stat()
            file.write_bytes(b"other")
            os.utime(file, ns=(info.st_atime_ns, info.st_mtime_ns))
            self.assertNotEqual(before, read())
            content = filesystem.snapshot([root], contents_only=True)
            before = read()
            file.chmod(0o644)
            self.assertNotEqual(before, read())
            before = read()
            link.unlink()
            link.symlink_to("missing")
            self.assertNotEqual(before, read())
            self.assertEqual(content, filesystem.snapshot([root], contents_only=True))
            file.unlink()
            self.assertNotEqual(content, filesystem.snapshot([root], contents_only=True))

    def test_fixture_resources(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            f = Fixture(root, root, root / "ledger")
            state = root / "state"
            home = root / "home"
            for path in (state, home, f.project):
                path.mkdir()
                path.chmod(0o700)
            for path in (state / "key with spaces", home / "marker", f.project / "jailbox.conf"):
                path.write_text("content")
                path.chmod(0o600)
            (state / "link").symlink_to(home)
            os.mkfifo(state / "fifo")

            home_bytes = filesystem.snapshot([home])
            common = filesystem.snapshot([state, f.project])
            kinds = ("container", "network", "volume")
            names = (f.dev, f.proxy, *f.networks, f.volume)
            all_pairs = [(k, n) for k in kinds for n in names]
            fail = ""

            def run(tool, *args, check=True):
                self.assertEqual(tool, "podman")
                kind, action, *rest = args
                if (kind, action) == ("volume", "ls"):
                    # Another worker removed its volume during enumeration.
                    raise subprocess.CalledProcessError(125, args, stderr=b"Error: no such volume")
                if (kind, action) == ("volume", "exists"):
                    self.assertFalse(check)
                    (name,) = rest
                    status = 125 if fail == "volume:exists" else int((kind, name) not in pairs)
                    return subprocess.CompletedProcess(args, status, b"", b"")
                self.assertTrue(check)
                if kind == "unshare":
                    result = subprocess.check_output(args[1:])
                    point = "unshare"
                elif action == "ls":
                    self.assertEqual(
                        rest,
                        ["--all", "--format", "{{.Names}}"]
                        if kind == "container"
                        else ["--format", "{{.Name}}"],
                    )
                    result = "\n".join(
                        ["x" + f.dev, f.dev + "-suffix", *(n for k, n in pairs if k == kind)]
                    ).encode()
                    point = kind + ":ls"
                elif rest[-1] == "{{.Mountpoint}}":
                    result = os.fsencode(home)
                    point = "mountpoint"
                else:
                    self.assertEqual(action, "inspect")
                    result = f"inspection:{kind}:{rest[0]}\n".encode()
                    point = kind + ":inspect"
                if fail == point:
                    if point == "volume:inspect":
                        # A fixture volume disappearing after exists is a failure.
                        raise subprocess.CalledProcessError(
                            125, args, stderr=b"Error: no such volume"
                        )
                    raise subprocess.CalledProcessError(42, args, result)
                return Mock(stdout=result)

            f.run = Mock(side_effect=run)
            for pairs in [[], *([pair] for pair in all_pairs), all_pairs]:
                expected = (
                    b"".join(f"{k}:{n}\ninspection:{k}:{n}\n".encode() for k, n in pairs)
                    + common
                    + (home_bytes if ("volume", f.volume) in pairs else b"")
                )
                f.run.reset_mock()
                self.assertEqual(snapshot(f), expected)
                calls = [c.args for c in f.run.call_args_list]
                self.assertEqual([c[1] for c in calls if c[2] == "ls"], ["container", "network"])
                self.assertEqual(
                    [c[3] for c in calls if c[1:3] == ("volume", "exists")], list(names)
                )
                self.assertEqual(sum(c[1] == "unshare" for c in calls), 1)
            fail = "volume:exists"
            with self.assertRaisesRegex(AssertionError, "could not inspect volume .*exit 125"):
                snapshot(f)
            for fail in (
                "container:ls",
                "network:ls",
                "container:inspect",
                "network:inspect",
                "volume:inspect",
                "mountpoint",
                "unshare",
            ):
                with self.assertRaises(subprocess.CalledProcessError):
                    snapshot(f)
            fail = ""
            self.assertEqual(f.filesystem(root / "missing", home), home_bytes)
            for roots in ((f.project / "jailbox.conf", home), (state, home / "marker")):
                with self.assertRaises(subprocess.CalledProcessError):
                    f.filesystem(*roots)


if __name__ == "__main__":
    unittest.main()
