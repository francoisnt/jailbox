#!/usr/bin/env python3
"""Plan the daily editor check using the newest release's own gate and Go series."""

from pathlib import Path
import sys
from tempfile import TemporaryDirectory

sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import compatibility_branch as branch
import compatibility_history as history
import dependency_updates as updates
from dependency_sources import codium_commit, editor_versions
import go_versions
from release_git import ROOT, commit, git

GATE = "tests/ci/editor-gate.py"


def plan(rows):
    tag = history.release_target(rows)
    if not tag or history.unsupported_release_recorded(rows, tag):
        return {}
    revision = commit("refs/tags/" + tag)
    entry = git("ls-tree", revision, "--", GATE)
    if not entry and updates.version_tuple(tag[1:]) <= (0, 5, 2):
        print(f"{tag} predates {GATE}; skipping the editor check.", file=sys.stderr)
        return {}
    if not entry.startswith(("100644 blob ", "100755 blob ")):
        raise ValueError(f"{tag} is missing a regular {GATE}")
    with TemporaryDirectory() as directory:
        module = Path(directory) / "go.mod"
        module.write_text(git("show", f"{revision}:src/go.mod") + "\n")
        try:
            version = go_versions.resolve(module)
        except go_versions.UnsupportedSeries as error:
            print(error, file=sys.stderr)
            return dict(release_tag=tag, release_go_version="unsupported")
    editors = editor_versions()
    if history.release_check_done(rows, tag, editors):
        return {}
    pinned, build = updates.codium_pin(updates.read_env(ROOT / "versions.env"))
    codium = editors["CODIUM_VERSION"]
    try:
        editors["CODIUM_COMMIT"] = build if codium == pinned else codium_commit(codium)
    except ValueError as error:
        # Report an incomplete lookup as an error so the next check retries.
        print(f"Error: {error}", file=sys.stderr)
    return dict(
        release_tag=tag,
        release_go_version=version,
        release_editors=updates.format_update(editors),
        release_editors_complete=str("CODIUM_COMMIT" in editors).lower(),
    )


if __name__ == "__main__":
    try:
        for key, value in plan(branch.rows()).items():
            print(f"{key}={value}")
    except branch.ERRORS as error:
        sys.exit(f"Error: {error}")
