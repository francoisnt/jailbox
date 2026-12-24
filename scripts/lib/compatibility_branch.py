"""Read and append compatibility history without modifying the tested checkout."""

from contextlib import contextmanager
import csv
from io import StringIO
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

import compatibility_history as history
from release_git import commit, git

BRANCH = "compatibility"
REF = f"refs/heads/{BRANCH}"
TRACKING = f"refs/remotes/origin/{BRANCH}"
FILE = "releases.csv"
ERRORS = (ValueError, KeyError, OSError, csv.Error, subprocess.CalledProcessError)


def fetch():
    try:
        git("fetch", "--quiet", "origin", f"+{REF}:{TRACKING}")
    except subprocess.CalledProcessError as error:
        raise ValueError(
            f"could not fetch the {BRANCH} branch, which holds the compatibility history."
        ) from error
    return commit(TRACKING)


def rows():
    return history.parse_rows(StringIO(git("show", f"{fetch()}:{FILE}")))


@contextmanager
def checkout(base):
    with TemporaryDirectory() as directory:
        path = Path(directory) / "checkout"
        git("worktree", "add", "--detach", path, base)
        try:
            yield path
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                git("worktree", "remove", "--force", path)
            except (OSError, subprocess.CalledProcessError) as error:
                if not failed:
                    raise
                print(f"Could not remove compatibility worktree: {error}", file=sys.stderr)


def record(row):
    target = row["target"] if row["kind"] == "release" else "published release editor check"
    base = fetch()
    for attempt in range(1, 4):
        with checkout(base) as path:
            if (path / FILE).is_symlink():
                raise ValueError("compatibility history must be a regular file")
            if not history.append(path / FILE, row):
                return
            git(
                "-c",
                "user.name=github-actions[bot]",
                "-c",
                "user.email=41898282+github-actions[bot]@users.noreply.github.com",
                "commit",
                "-m",
                f"Record tested compatibility for {target}",
                "--",
                FILE,
                cwd=path,
            )
            try:
                git("push", f"--force-with-lease={REF}:{base}", "origin", f"HEAD:{REF}", cwd=path)
                return
            except subprocess.CalledProcessError as error:
                current = fetch()
                if current == base:
                    raise ValueError(
                        f"Push failed while the {BRANCH} branch was unchanged. Not retrying."
                    ) from error
                base = current
        if attempt < 3:
            print(
                f"Push failed and the {BRANCH} branch changed; retrying the history append ({attempt}/3).",
                file=sys.stderr,
            )
    raise ValueError("Could not append compatibility; rerun this reporting job.")
