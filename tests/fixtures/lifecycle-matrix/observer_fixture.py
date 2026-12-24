"""Temporary project for exercising the real matrix observers."""

from pathlib import Path
import tempfile
import unittest
from unittest.mock import Mock
from lifecycle.fixture import Fixture
from lifecycle import observe as o


class Observer(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = Path(tmp.name).resolve()
        f = self.f = Fixture(self.root, self.root, self.root / "ledger")
        f.ledger.touch()
        f.defaults()
        f.case = self.root / "missing-proxy.up"
        f.case.mkdir()
        f.project.mkdir()

    def check_probe(self, name, good):
        f = self.f
        response = Mock(stdout=good, stderr=b"", returncode=0)
        f.run = Mock(return_value=response)
        o.probe(f, "initial", name, "allow")
        if name == "exec":
            f.run.assert_called_once_with(f.cli, "exec", "--", "cat", input=good, check=False)
        else:
            f.run.assert_called_once_with(f.cli, "connection-info", input=None, check=False)
        for bad in (
            b"",
            b"truncated",
            good[:-1],
            good + good,
            b"BadName\tvalue\0",
            b"proxy_url\t\0proxy_url\t\0",
        ):
            response.stdout = bad
            with self.assertRaises(AssertionError):
                o.probe(f, "initial", name, "allow")
        response.stdout = good
        response.returncode = 42
        response.stderr = b"failure"
        for expected in ("allow", "refuse"):
            with self.assertRaises(AssertionError):
                o.probe(f, "initial", name, expected)
        response.stdout = b""
        o.probe(f, "initial", name, "refuse")
        for bad in (b"", b"read-only observer attempted mutation"):
            response.stderr = bad
            with self.assertRaises(AssertionError):
                o.probe(f, "initial", name, "refuse")
