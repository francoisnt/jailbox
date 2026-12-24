"""Discover stable dependency versions and verify the VSCodium server identity."""

import json
from operator import itemgetter
from pathlib import Path
import re
import subprocess
import sys
import tarfile
from tempfile import TemporaryDirectory
import zlib

from dependency_updates import EDITOR_VERSION, IMAGE_VERSIONS, pending_updates, read_env, validate

ROOT = Path(__file__).resolve().parents[2]
CURL = ["curl", "-fsSL", "--retry", "3", "--retry-all-errors", "--connect-timeout", "10"]


def fetch(url, *options):
    return subprocess.check_output(
        [*CURL, "--retry-max-time", "45", "--max-time", "60", *options, url]
    )


def stable_extension(response):
    # Marketplace returns newest first. Skip versions marked as pre-releases.
    versions = response["results"][0]["extensions"][0]["versions"]
    for entry in versions:
        if not any(
            prop["key"] == "Microsoft.VisualStudio.Code.PreRelease" and prop["value"] == "true"
            for prop in entry.get("properties", [])
        ):
            return entry["version"]
    raise ValueError("no stable Remote SSH version")


def editor_version(service, url, select, *options):
    try:
        data = fetch(url, *options)
    except (OSError, subprocess.CalledProcessError) as error:
        raise ValueError(f"could not fetch {service} version after retries.") from error
    try:
        response = json.loads(data)
        version = select(response)
        if not isinstance(version, str) or not re.fullmatch(EDITOR_VERSION, version):
            raise ValueError("invalid editor version")
        return version
    except (ValueError, KeyError, IndexError, TypeError, AttributeError) as error:
        raise ValueError(f"{service} returned a response without a valid version.") from error


def editor_versions():
    query = {
        "filters": [{"criteria": [{"filterType": 7, "value": "ms-vscode-remote.remote-ssh"}]}],
        "flags": 17,  # IncludeVersions | IncludeVersionProperties
    }
    return {
        "CODIUM_VERSION": editor_version(
            "VSCodium GitHub releases",
            "https://api.github.com/repos/VSCodium/vscodium/releases/latest",
            itemgetter("tag_name"),
        ),
        "CODE_VERSION": editor_version(
            "VS Code update API",
            "https://update.code.visualstudio.com/api/update/linux-x64/stable/latest",
            itemgetter("productVersion"),
        ),
        "REMOTE_SSH_VERSION": editor_version(
            "VS Code Marketplace Remote SSH",
            "https://marketplace.visualstudio.com/_apis/public/gallery/extensionquery",
            stable_extension,
            "-X",
            "POST",
            "-H",
            "Content-Type: application/json",
            "-H",
            "Accept: application/json;api-version=3.0-preview.1",
            "-d",
            json.dumps(query),
        ),
        "OPEN_REMOTE_SSH_VERSION": editor_version(
            "Open VSX Open Remote SSH",
            "https://open-vsx.org/api/jeanp413/open-remote-ssh",
            itemgetter("version"),
        ),
    }


def stable_image(image):
    url = f"https://raw.githubusercontent.com/docker-library/official-images/master/library/{image}"
    candidates = []
    try:
        manifest = fetch(url).decode()
    except (OSError, subprocess.CalledProcessError, UnicodeError) as error:
        raise ValueError(
            f"could not fetch the {image} image manifest from Docker Official Images"
        ) from error
    for line in manifest.splitlines():
        if line.startswith("Tags: "):
            tags = [tag.strip() for tag in line[6:].split(",")]
            # Other groups may include numbered development releases such as Fedora Rawhide.
            if "latest" in tags:
                candidates.extend(tag for tag in tags if re.fullmatch(IMAGE_VERSIONS[image], tag))
    if len(candidates) != 1:
        raise ValueError(f"could not identify the numbered stable {image} image")
    return f"{image}:{candidates[0]}"


def go_series(script, *args):
    try:
        series = subprocess.check_output(["bash", script, *args], cwd=ROOT, text=True)
        return validate("GO_SERIES", series.rstrip("\n"))
    except (OSError, subprocess.CalledProcessError, ValueError) as error:
        raise ValueError(f"could not determine the Go series using {script}") from error


def newest_versions():
    newest = editor_versions()
    for image in IMAGE_VERSIONS:
        newest[f"BASE_IMAGE_{image.upper()}"] = stable_image(image)
    newest["GO_SERIES"] = go_series("scripts/go-version.sh", "--newest-series")
    return newest


def package_commit(path):
    with tarfile.open(path, "r:gz") as archive:
        products = [
            member
            for member in archive
            if member.isfile() and member.name.removeprefix("./") == "resources/app/product.json"
        ]
        if len(products) != 1:
            raise ValueError("the archive has no single product.json")
        with archive.extractfile(products[0]) as stream:
            product = json.load(stream)
    return validate("CODIUM_COMMIT", product.get("commit") if isinstance(product, dict) else None)


def codium_commit(version):
    """Read the build commit from the package. Release metadata names Microsoft's commit."""
    validate("CODIUM_VERSION", version)
    url = (
        f"https://github.com/VSCodium/vscodium/releases/download/{version}/"
        f"VSCodium-linux-x64-{version}.tar.gz"
    )
    try:
        with TemporaryDirectory() as directory:
            path = Path(directory) / "codium.tar.gz"
            subprocess.run([*CURL, "--retry-max-time", "120", url, "-o", path], check=True)
            return package_commit(path)
    except subprocess.CalledProcessError as error:
        raise ValueError(f"could not download the VSCodium {version} package") from error
    except (OSError, ValueError, tarfile.TarError, EOFError, zlib.error) as error:
        raise ValueError(f"could not read the VSCodium {version} package: {error}") from error


def available_updates():
    newest = newest_versions()
    pins = read_env(ROOT / "versions.env")
    pins["GO_SERIES"] = go_series("scripts/go-series.sh")
    return pending_updates(newest, pins), pins


def plan_updates():
    updates, _ = available_updates()
    if not updates:
        print("All dependency pins are current.", file=sys.stderr)
    elif "CODIUM_VERSION" in updates:
        updates["CODIUM_COMMIT"] = codium_commit(updates["CODIUM_VERSION"])
    return updates
