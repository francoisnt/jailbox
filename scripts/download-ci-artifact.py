#!/usr/bin/env python3
"""Download a public GitHub Actions artifact through nightly.link without a token."""

import argparse
from pathlib import Path
import re
import signal
import subprocess
import sys
from tempfile import TemporaryDirectory
from zipfile import BadZipFile, ZipFile
import zlib


def download(repo, artifact_id, output):
    # Stage on the destination filesystem. A failed download or CRC check must
    # leave the previous archive intact.
    with TemporaryDirectory(dir=output.parent) as directory:
        archive = Path(directory) / "artifact.zip"
        subprocess.run(
            [
                "curl",
                "--fail",
                "--silent",
                "--show-error",
                "--location",
                "--proto",
                "=https",
                "--proto-redir",
                "=https",
                "--connect-timeout",
                "15",
                "--max-time",
                "300",
                "--retry",
                "2",
                f"https://nightly.link/{repo}/actions/artifacts/{artifact_id}.zip",
                "--output",
                archive.name,
            ],
            cwd=directory,
            check=True,
        )
        try:
            with ZipFile(archive) as bundle:
                if bundle.testzip() is not None:
                    raise BadZipFile
        except (BadZipFile, RuntimeError, EOFError, zlib.error) as error:
            raise ValueError("downloaded artifact is not a valid ZIP.") from error
        archive.chmod(0o600)
        archive.replace(output)


def cancel(signum, frame):
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("repo", metavar="OWNER/REPO")
    parser.add_argument("artifact_id", metavar="ARTIFACT_ID")
    parser.add_argument("output", type=Path, metavar="OUTPUT.zip")
    args = parser.parse_args()
    if not re.fullmatch("[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+", args.repo) or not re.fullmatch(
        "[1-9][0-9]*", args.artifact_id
    ):
        parser.error("expected OWNER/REPO and a positive numeric artifact ID.")
    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, cancel)
    try:
        download(args.repo, args.artifact_id, args.output)
    except subprocess.CalledProcessError as error:
        sys.exit(f"Error: curl exited with status {error.returncode}.")
    except OSError as error:
        if error.filename == "curl" and isinstance(error, FileNotFoundError):
            sys.exit("Error: curl is required to download artifacts.")
        sys.exit(f"Error: could not save artifact ({error.strerror}).")
    except ValueError as error:
        sys.exit(f"Error: {error}")
    print(f"Downloaded artifact {args.artifact_id} from {args.repo}.")
