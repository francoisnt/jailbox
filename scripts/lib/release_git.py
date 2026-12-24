"""Git operations anchored at the checkout, independent of the caller's directory."""

from pathlib import Path
import subprocess

from dependency_updates import SHA

ROOT = Path(__file__).resolve().parents[2]


def git(*args, cwd=None, input=None, quiet=False):
    return subprocess.check_output(
        ["git", *args],
        cwd=cwd or ROOT,
        input=input,
        text=True,
        stderr=subprocess.DEVNULL if quiet else None,
    ).rstrip("\n")


def commit(ref):
    value = git("rev-parse", "--verify", f"{ref}^{{commit}}")
    if not SHA.fullmatch(value):
        raise ValueError(f"could not resolve {ref} to a commit")
    return value
