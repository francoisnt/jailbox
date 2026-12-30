"""Disposable release builds and independent expectations for native assets."""

from pathlib import Path
import os
import shutil
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[2]


def platform():
    system, _, _, _, machine = os.uname()
    arch = {"x86_64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[machine]
    return {"Linux": "linux", "Darwin": "darwin"}[system] + "-" + arch


def image_pins(target):
    # Independent fixture tags make stale or hard-coded images visible.
    pins = target / "versions.env"
    pins.write_text('BASE_IMAGE_ALPINE="alpine:3.24"\nBASE_IMAGE_DEBIAN="debian:12"\n')
    return pins


def source_tree(target):
    target.mkdir()
    image_pins(target)
    for name in ("cmd", "internal", "scripts", "docs"):
        shutil.copytree(
            ROOT / name,
            target / name,
            symlinks=True,
            ignore=shutil.ignore_patterns(".env", ".env.*", "__pycache__", "_assets"),
        )
    for name in ("LICENSE", "README.md", "Containerfile", "install.sh", "go.mod", "go.sum"):
        shutil.copy2(ROOT / name, target / name)
    return target


def build(source, version, env=None, *, reject=False):
    result = subprocess.run(
        [sys.executable, source / "scripts/build_tarball.py", version],
        cwd=source,
        env=env,
        capture_output=True,
    )
    if bool(result.returncode) != reject:
        raise AssertionError(result)
    return result.stderr


def unpack(archive, root):
    subprocess.run(["tar", "-xzf", archive, "-C", root], check=True)


def installation(root):
    return dict(
        os.environ,
        JAILBOX_INSTALL_DIR=str(root / "share/jailbox"),
        JAILBOX_BIN_DIR=str(root / "bin"),
    )
