from pathlib import Path
import sys
import unittest
import os
import shutil
from unittest.mock import Mock, patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tests/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/lifecycle-matrix"))
from observer_fixture import Observer
from lifecycle import observe as o
from cli_fixture import prepare


class Connection(Observer):
    def test_probes(self):
        f = self.f
        f.generation = Path("/state with spaces/ssh-generation")
        f.dev = "jailbox-project-012345abcdef"
        f.hash = "012345abcdef"
        golden = b"ssh_config\t/state with spaces/ssh-generation/ssh_config\0ssh_host\tjailbox-project-012345abcdef\0remote_path\t/home/jailbox/project\0project_id\t012345abcdef\0proxy_url\t\0git_relay\toff\0ephemeral_home\tfalse\0"
        self.check_probe("connection", golden)

    def test_real_mutation_guard(self):
        f = self.f
        f.env.update(prepare(self.root, f.project))
        f.configure(GIT_RELAY="off")
        (f.cli.parent / "libexec").mkdir(parents=True)
        shutil.copy(os.environ["CONVERGENCE_TEST_CORE"], f.cli.parent / "libexec/jailbox-core")
        f.cli.symlink_to("libexec/jailbox-core")
        for name in ("container", "libexec/images", "libexec/linux-amd64", "libexec/linux-arm64"):
            (f.cli.parent / name).symlink_to(ROOT / "src" / name)
        actual = f.run

        def substitute(*args, **options):
            if args[1] == "connection-info":
                return actual(f.cli, "up", check=False)
            return Mock(stdout=b"absent\n", stderr=b"", returncode=0)

        f.run = substitute
        with (
            patch.object(o, "snapshot", return_value=b""),
            patch.object(o, "images", return_value=b""),
            self.assertRaisesRegex(AssertionError, "attempted mutation"),
        ):
            o.observe(f, "initial", "absent", "refuse", "readiness")


if __name__ == "__main__":
    unittest.main()
