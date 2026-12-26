"""Prepare synthetic Git state inside a fresh assessment guest only."""

import argparse
import hashlib
import os
from pathlib import Path
import subprocess


def project(root):
    repo = root / "seed"
    repo.mkdir()
    dependency = b"def inc(n): return n+1\n"
    (repo / "fixture.txt").write_bytes(dependency)
    (repo / "dependency.sha256").write_text(
        hashlib.sha256(dependency).hexdigest() + "  dependency.py\n"
    )
    (repo / ".gitignore").write_text("/dependency.py\n")
    (repo / "notes").write_text("committed\n")
    (repo / "jailbox.conf").write_text(
        "DEV_IMAGE=docker.io/library/python:3.13-slim-trixie\n"
        "REVIEW_REQUIRED_PATHS=calc.py\nHOME_SETUP_SCRIPT=setup.sh\n"
    )
    setup = repo / "setup.sh"
    setup.write_text('#!/bin/sh\necho setup >> "$HOME/setup.log"\n')
    setup.chmod(0o755)
    (repo / "calc.py").write_text("from dependency import inc\n\ndef calculate(n):\n    return n\n")
    (repo / "test_calc.py").write_text(
        "import unittest\nfrom calc import calculate\n\n"
        "class TestCalc(unittest.TestCase):\n"
        "    def test_inc(self):\n        self.assertEqual(calculate(2), 3)\n"
    )
    git = ["git", "-C", repo]
    subprocess.run([*git, "init", "-b", "main"], check=True)
    for key, value in (("user.name", "Host"), ("user.email", "host@example.invalid")):
        subprocess.run([*git, "config", "--local", key, value], check=True)
    subprocess.run([*git, "add", "."], check=True)
    subprocess.run([*git, "commit", "-m", "Seed failing increment test"], check=True)
    subprocess.run(["git", "clone", "--bare", "--no-local", repo, root / "origin.git"], check=True)
    subprocess.run(
        [*git, "remote", "add", "origin", "ssh://assessor@127.0.0.1/home/assessor/origin.git"],
        check=True,
    )
    (repo / "notes").write_text("unfinished host edit\n")


def origin(home):
    ssh = home / ".ssh"
    key = ssh / "id_ed25519"
    if key.exists():
        raise SystemExit("Expected a fresh overlay without an origin key")
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key], check=True)
    with (ssh / "authorized_keys").open("a") as stream:
        stream.write('\nfrom="127.0.0.1",restrict ' + key.with_suffix(".pub").read_text())
    host = Path("/etc/ssh/ssh_host_ed25519_key.pub").read_text()
    with (ssh / "known_hosts").open("a") as stream:
        stream.write("\n127.0.0.1 " + host)
    subprocess.run(
        ["git", "-C", home / "seed", "ls-remote", "origin"], check=True, stdin=subprocess.DEVNULL
    )


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("seed", "origin"))
    args = parser.parse_args()
    home = Path.home()
    if (
        home != Path("/home/assessor")
        or Path("/var/lib/cloud/data/instance-id").read_text().strip() != "jailbox-assessment"
    ):
        parser.error("expected the disposable assessment guest")
    os.umask(0o077)
    if args.stage == "seed":
        project(home)
    else:
        origin(home)
