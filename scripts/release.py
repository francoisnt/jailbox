#!/usr/bin/env python3
"""Choose the next version and dispatch the GitHub Actions release workflow."""

import argparse
import base64
import os
from pathlib import Path
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent / "lib"))
import go_versions
import release_notes as notes
from release_git import commit, git
from release_selection import BUMPS, higher, inspect_release


def prepare_dispatch():
    if git("status", "--porcelain"):
        raise ValueError("working tree is not clean (commit or stash changes before releasing)")
    if "origin" not in git("remote").splitlines():
        raise ValueError("origin remote is required for releases")
    branch = git("branch", "--show-current")
    if not branch:
        raise ValueError("releases must be cut from a branch, not detached HEAD")
    expected = os.environ.get("RELEASE_BRANCH")
    if not expected:
        try:
            expected = git(
                "symbolic-ref", "--short", "refs/remotes/origin/HEAD", quiet=True
            ).removeprefix("origin/")
        except subprocess.CalledProcessError:
            expected = "master"
    if branch != expected:
        raise ValueError(f"releases must be cut from {expected} (current branch: {branch})")
    upstream = git("for-each-ref", "--format=%(upstream)", f"refs/heads/{branch}")
    if upstream != f"refs/remotes/origin/{branch}":
        raise ValueError(f"release branch must track origin/{branch}")
    git("fetch", "--tags", "origin", branch)
    if commit("HEAD") != commit(f"refs/remotes/origin/{branch}"):
        raise ValueError(f"HEAD must match origin/{branch} before releasing")


def dispatch(release, first_major, minimum, assessed, highlights):
    tag = "release-request"
    if first_major:
        tag += "-first-major"
    elif minimum:
        tag += "-bump-" + minimum
    tagger = git(
        "-c",
        "user.name=jailbox release request",
        "-c",
        "user.email=release-request@jailbox.invalid",
        "var",
        "GIT_COMMITTER_IDENT",
    )
    encoded = base64.b64encode(highlights.encode()).decode("ascii")
    annotation = (
        f"object {release.target}\ntype commit\ntag {tag}\ntagger {tagger}\n\n"
        f"{notes.REQUEST_HEADER}\n{release.tag}\n{release.previous}\n{release.target}\n{assessed}\n{encoded}\n"
    )
    oid = git("mktag", input=annotation)
    if not notes.SHA.fullmatch(oid):
        raise ValueError("could not create annotated release request")
    git("push", "origin", f"{oid}:refs/tags/{tag}-{oid}")
    print(f"Pushed {tag}-{oid}; the release workflow will tag and publish after the gate passes.")
    print("Follow it in GitHub Actions (Release workflow).")


def preview(release, version, draft=None):
    reviewed = notes.reviewed_notes(release.target, version)
    advice = ""
    if reviewed is None and draft is None:
        draft, advice = notes.draft_highlights(release)
    if advice:
        print(advice)
    print(
        notes.render(
            version,
            release.tag,
            release.previous,
            release.target,
            reviewed or draft,
            False,
            release.changes,
        ),
        end="",
    )
    # Reuse a draft across bumps, but never send reviewed text in a request tag.
    return None if reviewed else draft


def main():
    parser = argparse.ArgumentParser(
        description=__doc__,
        allow_abbrev=False,
        formatter_class=argparse.RawDescriptionHelpFormatter,
        epilog="Use --yes to skip the bump prompt for unattended previews\nRELEASE_BRANCH defaults to origin HEAD or master.",
    )
    parser.add_argument("--yes", action="store_true", help="Accept defaults without prompting")
    parser.add_argument(
        "--dry-run", action="store_true", help="Preview release notes without dispatching"
    )
    parser.add_argument(
        "--print-version", action="store_true", help="Print only the selected version"
    )
    parser.add_argument(
        "--assessed-go-version",
        help="Exact Go version used to assess the candidate (required for dispatch)",
    )
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--first-major", action="store_true", help="Release v1.0.0")
    group.add_argument("--bump", choices=BUMPS, action="append", help="Minimum version bump")
    args = parser.parse_args()
    if args.bump and len(args.bump) > 1:
        parser.error("--bump may only be supplied once")
    minimum = args.bump[0] if args.bump else None

    dispatching = not (args.dry_run or args.print_version)
    if dispatching:
        if not args.assessed_go_version:
            parser.error("--assessed-go-version is required to dispatch a release")
        go_versions.resolve(requested=args.assessed_go_version)
        prepare_dispatch()
    elif "origin" in git("remote").splitlines():
        try:
            git("fetch", "--tags", "origin")
        except subprocess.CalledProcessError:
            print(
                "Warning: could not fetch tags from origin; using local tags only.", file=sys.stderr
            )
    release = inspect_release(require_published=dispatching)
    version, reason = release.select(minimum, args.first_major)
    if args.print_version:
        print(version)
        return

    highlights = preview(release, version)
    if not args.yes and not args.first_major:
        if release.automatic:
            print(f"Automatic bump: {release.automatic}.")
        if minimum:
            print(f"Requested minimum bump: {minimum}.")
        print(f"Selected version after applying the minimum: {version}.")
        answer = input(
            "Press Enter to keep it, or request a higher bump (patch/minor/major): "
        ).strip()
        if answer:
            if answer not in BUMPS:
                raise ValueError("bump must be patch, minor, or major")
            minimum = higher(minimum, answer)
            initial = version
            version, reason = release.select(minimum)
            if version != initial:
                highlights = preview(release, version, highlights)
    print(f"Selected version: {version}\nBump reason: {reason}\n")
    if args.dry_run:
        print("Dry run: no release dispatched.")
    elif args.yes or input(
        f"Dispatch the release workflow for {version}? The tag and GitHub Release are created only after the release gate passes. [Y/n]: "
    ).strip() in ("", "y", "Y", "yes", "YES"):
        dispatch(release, args.first_major, minimum, args.assessed_go_version, highlights or "")
    else:
        print("Release cancelled.")


if __name__ == "__main__":
    try:
        main()
    except KeyboardInterrupt:
        print("Release cancelled.", file=sys.stderr)
        sys.exit(130)
    except (ValueError, OSError, EOFError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
