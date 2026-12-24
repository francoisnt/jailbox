#!/usr/bin/env python3
"""Build verified Git 2.34 and run fresh host relay and review integration tests."""

from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
from time import monotonic

ROOT = Path(__file__).resolve().parents[2]
VERSION = "2.34.0"
SHA256 = "fd6cb9b26665794c61f9ca917dcf00e7c19b0c02be575ad6ba9354fa6962411f"


@contextmanager
def timing(phase):
    start = monotonic()
    try:
        yield
    finally:
        print(f"Git {VERSION} {phase}: {monotonic() - start:.2f}s", flush=True)


def build(directory):
    archive = directory / f"git-{VERSION}.tar.xz"
    prefix = directory / "install"
    with timing("download and verify"):
        subprocess.run(
            [
                "curl",
                "-fsSL",
                "--retry",
                "3",
                "--connect-timeout",
                "20",
                "--max-time",
                "180",
                f"https://www.kernel.org/pub/software/scm/git/{archive.name}",
                "-o",
                archive,
            ],
            check=True,
        )
        if hashlib.sha256(archive.read_bytes()).hexdigest() != SHA256:
            raise ValueError("Git source checksum mismatch")
    with timing("extract, compile and install"):
        subprocess.run(["tar", "-xJf", archive], cwd=directory, check=True)
        for target in ("all", "install"):
            subprocess.run(
                [
                    "make",
                    "-j2",
                    f"prefix={prefix}",
                    "NO_GETTEXT=YesPlease",
                    "NO_TCLTK=YesPlease",
                    target,
                ],
                cwd=directory / f"git-{VERSION}",
                check=True,
            )
    return prefix


def exercise(prefix):
    env = dict(
        os.environ,
        PATH=f"{prefix}/bin:{os.environ['PATH']}",
        CGO_ENABLED="0",
        GOTOOLCHAIN="local",
        GOWORK="off",
    )
    actual = subprocess.check_output([prefix / "bin/git", "--version"], text=True).strip()
    if actual != f"git version {VERSION}":
        raise ValueError(f"expected Git {VERSION}, got {actual}")
    print(actual, flush=True)
    for phase, args in (
        ("relay", ["./host/core/internal/gitrelay"]),
        (
            "review",
            [
                "-run",
                "TestIntegration|TestReviewStreamsMergeEditorOutput",
                "./host/frontend/cmd/jailbox",
            ],
        ),
    ):
        with timing(phase):
            subprocess.run(
                ["go", "test", "-mod=readonly", "-count=1", *args],
                cwd=ROOT / "src",
                env=env,
                check=True,
            )


if __name__ == "__main__":
    try:
        with TemporaryDirectory(
            prefix="jailbox-minimum-git.", dir=os.environ.get("RUNNER_TEMP") or None
        ) as directory:
            exercise(build(Path(directory)))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
