"""Identify a validated release and start a private assessment record."""

import argparse
import json
import os
import re
import sys
import shutil
import tempfile
from datetime import datetime, timezone
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "scripts/lib"))
from release_assets import archives, checksum
from release_bundle import PACKAGE_ERRORS, validate


def identify(directory, version, commit, go):
    if not re.fullmatch(r"[0-9a-f]{40}", commit) or not re.fullmatch(r"\d+\.\d+\.\d+", go):
        raise ValueError("use the full Git SHA and exact Go patch version from the build record")
    validate(version, directory)
    target = "linux-amd64"
    archive = next(name for platform, name, _ in archives(version) if platform == target)
    digest = checksum(directory / archive)
    return dict(
        version=version,
        commit=commit,
        go=go,
        target=target,
        archive=archive,
        sha256=digest,
        installer_sha256=checksum(directory / "install.sh"),
        procedure_sha256=checksum(Path(__file__).with_name("SKILL.md")),
    )


def start(record):
    stamp = datetime.now(timezone.utc).strftime("%Y%m%dT%H%M%SZ")
    logs = ROOT / "testlog"
    logs.mkdir(exist_ok=True)
    run = Path(tempfile.mkdtemp(dir=logs, prefix=f"assess-{stamp}-{record['commit'][:8]}-"))
    (run / "environment.json").write_text(json.dumps(record, indent=2) + "\n")
    (run / "results.json").write_text("{}\n")
    (run / "evidence").mkdir()
    shutil.copyfile(ROOT / "tests/fixtures/release-installer/curl.py", run / "curl")
    (run / "curl").chmod(0o700)
    return run


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("version")
    parser.add_argument("commit")
    parser.add_argument("go")
    args = parser.parse_args()
    os.umask(0o077)
    try:
        record = identify(args.directory, args.version, args.commit, args.go)
        print(start(record).relative_to(ROOT))
    except PACKAGE_ERRORS as error:
        parser.error(str(error))
