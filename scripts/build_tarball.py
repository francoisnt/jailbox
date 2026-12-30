#!/usr/bin/env python3
"""Build and validate all platform archives, the installer and checksums in dist/."""

import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import signal
import sys
import tarfile
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/lib"))
from release_assets import CONTAINERS, archives, asset_names, checksum
from release_bundle import HOST_PROGRAMS, PACKAGE_ERRORS, check_version, validate
import shell_syntax

ignore_local = shutil.ignore_patterns(".env", ".env.*", "__pycache__")


def prepare(tree, version):
    tree.mkdir()
    for name in ("README.md", "LICENSE"):
        shutil.copy2(ROOT / name, tree)
    shutil.copytree(
        ROOT / "docs",
        tree / "docs",
        symlinks=True,
        ignore=ignore_local,
    )
    (tree / "VERSION").write_text(version[1:] + "\n", encoding="ascii")
    installer = tree / "install.sh"
    pinned, count = re.subn(
        rb'(?m)^RELEASE_VERSION=""$',
        f'RELEASE_VERSION="{version}"'.encode(),
        (ROOT / "install.sh").read_bytes(),
    )
    if count != 1:
        raise ValueError("expected one unpinned installer version")
    installer.write_bytes(pinned)
    installer.chmod(0o755)
    shutil.copy(installer, tree.parent / "install.sh")


def build(version):
    check_version(version)
    if any(os.path.lexists(base / "VERSION") for base in (ROOT, ROOT / "bin")):
        raise ValueError("refusing to package an existing VERSION stamp")
    shell_syntax.check()
    dist = ROOT / "dist"
    dist.mkdir(exist_ok=True)
    with TemporaryDirectory(prefix=".build.", dir=dist) as temp:
        stage = Path(temp)
        tree = stage / f"jailbox-{version}"
        prepare(tree, version)
        programs = stage / "programs"
        # Wait even on SIGTERM. Killing just Bash can leave Go writing into
        # the stage after the temporary directory has been removed.
        command = ["bash", "scripts/build-programs.sh", "--release", programs, version[1:]]
        with subprocess.Popen(command, cwd=ROOT) as compiler:
            if status := compiler.wait():
                raise subprocess.CalledProcessError(status, command)
        shutil.copytree(programs / "images", tree / "images")
        for target in CONTAINERS:
            (tree / target).mkdir(parents=True)
            shutil.copy(programs / target / "jailbox-container", tree / target)
        for platform, archive, latest in archives(version):
            for name in HOST_PROGRAMS:
                shutil.copy(programs / "core" / platform / name, tree)
            with tarfile.open(stage / archive, "w:gz", compresslevel=6) as bundle:
                bundle.add(tree, arcname=tree.name)
            shutil.copyfile(stage / archive, stage / latest)
        (stage / "SHA256SUMS").write_text(
            "".join(f"{checksum(stage / name)}  {name}\n" for name in asset_names(version)),
            encoding="ascii",
        )
        validate(version, stage)
        for name in (*asset_names(version), "SHA256SUMS"):
            (stage / name).replace(dist / name)
    for _, archive, latest in archives(version):
        print(f"dist/{archive}\ndist/{latest}")


if __name__ == "__main__":
    # Unwind temporary directories when a build is cancelled.
    signal.signal(signal.SIGTERM, lambda signum, frame: sys.exit(128 + signum))
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("version", metavar="vMAJOR.MINOR.PATCH")
    try:
        build(parser.parse_args().version)
    except PACKAGE_ERRORS as error:
        sys.exit(f"Error: {error}")
