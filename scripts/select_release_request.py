#!/usr/bin/env python3
"""Validate the workflow request, select a release or remove its unchanged request ref."""

import argparse
import os
from pathlib import Path
import re
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import go_versions
from release_git import commit, git
from release_notes import read_request, reviewed_notes, SHA
from release_selection import BUMPS, inspect_release


def require_default_branch():
    branch = os.environ["DEFAULT_BRANCH"]
    if os.environ["GITHUB_EVENT_NAME"] == "workflow_dispatch":
        if os.environ["GITHUB_REF"] != f"refs/heads/{branch}":
            raise ValueError(f"Start a manual release from {branch}.")
    else:
        git("fetch", "origin", branch)
        if commit("HEAD") != commit(f"refs/remotes/origin/{branch}"):
            raise ValueError(f"release-request must point at the head of {branch}")


def cleanup(tag, oid):
    if SHA.fullmatch(oid):
        ref = "refs/tags/" + tag
        if git("ls-remote", "--refs", "origin", ref) == f"{oid}\t{ref}":
            git("push", f"--force-with-lease={ref}:{oid}", "origin", ":" + ref)


def main():
    parser = argparse.ArgumentParser(description=__doc__, allow_abbrev=False)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--cleanup", action="store_true")
    mode.add_argument("--check-branch", action="store_true")
    args = parser.parse_args()
    if args.check_branch:
        return require_default_branch()
    tag = ""
    if os.environ.get("RELEASE_EVENT") == "push":
        tag = os.environ.get("REQUEST_TAG", "")
        match = re.fullmatch(
            r"release-request(?:(-first-major)|-bump-("
            + "|".join(BUMPS)
            + r"))?(?:-([0-9a-f]{40}))?",
            tag,
        )
        if not match:
            parser.error("invalid release request tag")
        first, minimum, oid = match.groups()
        if args.cleanup:
            return cleanup(tag, oid or os.environ.get("REQUEST_AFTER", ""))
    elif os.environ.get("RELEASE_EVENT") == "workflow_dispatch" and not args.cleanup:
        value = os.environ.get("FIRST_MAJOR") or "false"
        bump = os.environ.get("BUMP") or "auto"
        if value not in ("true", "false") or bump not in (*BUMPS, "auto"):
            parser.error("invalid release inputs")
        first = value == "true"
        minimum = None if bump == "auto" else bump
    else:
        parser.error("unsupported release event")
    release = inspect_release()
    version, reason = release.select(minimum, bool(first))
    if tag:
        assessed, highlights = read_request(tag, release)
    else:
        assessed = os.environ.get("ASSESSED_GO_VERSION")
        highlights = ""
    newest = os.environ.get("RESOLVED_GO_VERSION")
    if not assessed:
        raise ValueError("missing assessed Go version")
    if go_versions.resolve(requested=assessed) != newest:
        raise ValueError(
            f"Supply the assessed Go version matching the newest patch ({newest}). "
            "If the patch changed, rebuild and reassess the candidate."
        )
    reviewed_notes(release.target, version)
    print(f"Bump reason: {reason}", file=sys.stderr)
    if output := os.environ.get("GITHUB_OUTPUT"):
        with open(output, "a") as stream:
            print(f"version={version}\ncommit={release.target}", file=stream)
            print(f"previous_tag={release.tag}\nprevious_commit={release.previous}", file=stream)
            print(f"highlights={highlights}", file=stream)
    print(version)


if __name__ == "__main__":
    try:
        main()
    except (KeyError, ValueError, OSError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
