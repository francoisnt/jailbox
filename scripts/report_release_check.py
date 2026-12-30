#!/usr/bin/env python3
"""Record the daily editor check and file an issue for a confirmed failure."""

import os
from pathlib import Path
import subprocess
import sys

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import compatibility_branch as branch
from compatibility_history import TAG, check_row, recorded
from dependency_updates import parse_env
from release_git import commit, git


def issue(tag, env):
    if env["RELEASE_GO_VERSION"] == "unsupported":
        title = f"Release {tag} uses an unsupported Go series"
        description = (
            f"Go has stopped supporting the series used by {tag}. A new jailbox release is needed."
        )
    else:
        title = f"Release {tag} fails with new editors"
        description = f"The editor tests for {tag} failed twice with `{env['RELEASE_EDITORS']}`."
    body = (
        f"{description}\n\nRun: {env['RUN_URL']}\n\n"
        f"To retry, delete the matching editor-check row for {tag} in {branch.FILE} on the {branch.BRANCH} branch."
    )
    subprocess.run(
        [
            "gh",
            "label",
            "create",
            "release-check",
            "--description",
            "Filed by the published release editor check",
            "--force",
        ],
        capture_output=True,
    )
    subprocess.run(
        ["gh", "issue", "create", "--label", "release-check", "--title", title, "--body", body],
        check=True,
    )


def report(env):
    tag = env["RELEASE_TAG"]
    if not TAG.fullmatch(tag):
        raise ValueError("invalid release tag")
    ref = "refs/tags/" + tag
    git("fetch", "--quiet", "origin", f"{ref}:{ref}")
    revision = commit(ref)
    pins = parse_env(git("show", f"{revision}:versions.env"))
    row = check_row(tag, revision, pins, env)
    print(f"Published release check for {tag}: {row['result']}")
    if recorded(branch.rows(), row):
        print("This result is already recorded.")
    else:
        if row["result"] == "fail":
            issue(tag, env)
        branch.record(row)
    return row["result"] == "pass"


if __name__ == "__main__":
    try:
        sys.exit(0 if report(os.environ) else 1)
    except branch.ERRORS as error:
        sys.exit(f"Error: {error}")
