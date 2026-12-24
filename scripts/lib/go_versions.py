"""Resolve the checkout or a release's Go series before installing Go."""

import json
import os
from pathlib import Path
import re
import subprocess

from dependency_updates import validate, version_tuple

ROOT = Path(__file__).resolve().parents[2]
MODULE = ROOT / "src/go.mod"


class UnsupportedSeries(ValueError):
    """Only a successful lookup can establish the end of support."""


def module_series(module=MODULE):
    # The checkout bootstrap owns the go directive grammar.
    try:
        value = subprocess.check_output(["bash", ROOT / "scripts/go-series.sh", module], text=True)
        return validate("GO_SERIES", value.rstrip("\n"))
    except (OSError, subprocess.CalledProcessError) as error:
        raise ValueError("could not determine the Go series from go.mod") from error


def supported():
    fixture = os.environ.get("GO_RELEASE_LISTING")
    try:
        data = (
            Path(fixture).read_bytes()
            if fixture
            else subprocess.check_output(
                ["curl", "-fsSL", "--retry", "3", "https://go.dev/dl/?mode=json"]
            )
        )
        releases = []
        for entry in json.loads(data):
            if entry["stable"] is False:
                continue
            version = entry["version"]
            if entry["stable"] is not True or not re.fullmatch(
                r"go1\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)", version
            ):
                raise ValueError("invalid stable Go release")
            releases.append(version[2:])
    except (ValueError, KeyError, TypeError, OSError, subprocess.CalledProcessError) as error:
        raise ValueError("could not determine supported Go series from go.dev") from error
    if not releases:
        raise ValueError("go.dev listed no supported Go series")
    return sorted(releases, key=version_tuple, reverse=True)


def newest_series():
    return supported()[0].rsplit(".", 1)[0]


def resolve(module=MODULE, requested=None):
    series = module_series(module)
    if requested is not None:
        if not re.fullmatch(re.escape(series) + r"\.(0|[1-9][0-9]*)", requested):
            raise ValueError(f"Go version '{requested}' is not a release of the Go {series} series")
        return requested
    versions = supported()
    for version in versions:
        if version.startswith(series + "."):
            return version
    names = ", ".join("go" + v for v in versions)
    path = module.relative_to(ROOT) if module.is_relative_to(ROOT) else module
    raise UnsupportedSeries(
        f"Go {series} is no longer supported; update {path} (supported: {names})"
    )
