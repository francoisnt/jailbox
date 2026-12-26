#!/usr/bin/env python3
"""Serve the requested pinned or latest asset from a local release directory."""

from pathlib import Path
import os
import shutil
import sys

flag, url, option, destination = sys.argv[1:]
assert (flag, option) == ("-fsSL", "-o")
with open(os.environ["INSTALLER_REQUESTS"], "a") as stream:
    print(url, file=stream)
base, asset = url.rsplit("/", 1)
prefix = "https://github.com/francoisnt/jailbox/releases/"
assets = {
    "latest/download": "INSTALLER_ASSETS",
    "download/v9.8.8": "INSTALLER_ASSETS",
    "download/v9.8.7": "INSTALLER_PINNED_ASSETS",
}
if tag := os.environ.get("INSTALLER_TEST_TAG"):
    assets = {f"download/{tag}": "INSTALLER_ASSETS"}
assert base.startswith(prefix)
assert asset == "SHA256SUMS" or (asset.startswith("jailbox-latest-") and asset.endswith(".tar.gz"))
shutil.copyfile(Path(os.environ[assets[base.removeprefix(prefix)]]) / asset, destination)
