"""Release filenames and checksum manifest shared by packaging and publication."""

import hashlib
import re
from pathlib import Path

PLATFORMS = (Path(__file__).resolve().parents[1] / "release-platforms.txt").read_text().splitlines()
CONTAINERS = [target for target in PLATFORMS if target.startswith("linux-")]
if (
    not CONTAINERS
    or len(set(PLATFORMS)) != len(PLATFORMS)
    or any(not re.fullmatch("[a-z0-9]+-[a-z0-9]+", target) for target in PLATFORMS)
):
    raise ValueError("invalid scripts/release-platforms.txt")


def archives(version):
    for platform in PLATFORMS:
        yield platform, f"jailbox-{version}-{platform}.tar.gz", f"jailbox-latest-{platform}.tar.gz"


def asset_names(version):
    for _, archive, latest in archives(version):
        yield archive
        yield latest
    yield "install.sh"


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def release_assets(version, directory):
    names = set(asset_names(version))
    checksums = directory / "SHA256SUMS"
    entries = checksums.read_text(encoding="ascii").splitlines()
    if len(entries) != len(names):
        raise ValueError("unexpected number of release checksums")
    assets = [checksums]
    for line in entries:
        match = re.fullmatch(r"([0-9a-f]{64})  (.+)", line)
        if not match or match[2] not in names:
            raise ValueError("unexpected release checksum entry")
        digest, name = match.groups()
        names.remove(name)
        asset = directory / name
        if checksum(asset) != digest:
            raise ValueError(f"checksum mismatch for {name}")
        assets.append(asset)
    return sorted(assets)
