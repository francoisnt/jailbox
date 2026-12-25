#!/usr/bin/env python3
"""Run ShellCheck on all scripts or --worktree changes. Forward remaining options."""

import os
from pathlib import Path
import signal
import subprocess
import sys

sys.dont_write_bytecode = True
ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "scripts/lib"))
from shell_syntax import CONTAINER, LAUNCHER, interpreter, sources


def changed_paths():
    # Include index changes even when the worktree was subsequently edited back.
    paths = set()
    for args in (
        ["diff", "--name-only", "-z", "--no-renames"],
        ["diff", "--cached", "--name-only", "-z", "--no-renames"],
        ["ls-files", "--others", "--exclude-standard", "-z"],
    ):
        for name in subprocess.check_output(["git", *args]).split(b"\0"):
            if name and os.path.exists(name):
                paths.add(Path(os.fsdecode(name)))
    return sorted(paths)


def flags(path, shell):
    option = f"--shell={shell}"
    if path == LAUNCHER:
        return ("--check-sourced", "--external-sources", option)
    if CONTAINER in path.parents:
        return (option,)
    if Path("src/host") in path.parents:
        return ("--external-sources", option, "--exclude=SC2034,SC2329")
    return ("--external-sources", option)


def lint(worktree, options):
    # Validate every interpreter before starting any analysis.
    groups = {}
    for path in changed_paths() if worktree else sources("tests"):
        if shell := interpreter(path):
            groups.setdefault(flags(path, shell), []).append(str(path))
    if not groups:
        print("Worktree ShellCheck: no changed shell files (partial coverage).")
        return 0
    status = 0
    for context, files in groups.items():
        if worktree:
            print("Worktree ShellCheck: " + ", ".join(files), flush=True)
        result = subprocess.run(["shellcheck", *context, *options, "--", *files])
        if result.returncode and not status:
            status = result.returncode
    if worktree and not status:
        count = sum(map(len, groups.values()))
        print(f"Worktree ShellCheck passed: {count} changed shell file(s); partial coverage.")
    elif not worktree:
        print("ShellCheck failed" if status else "ShellCheck passed")
    return status if worktree else int(bool(status))


def cancel(signum, frame):
    # Unwind subprocess.run so a signal sent to the driver also reaps ShellCheck.
    raise SystemExit(128 + signum)


if __name__ == "__main__":
    os.chdir(ROOT)
    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        signal.signal(sig, cancel)
    worktree = sys.argv[1:2] == ["--worktree"]
    try:
        sys.exit(lint(worktree, sys.argv[2:] if worktree else sys.argv[1:]))
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"{'Worktree ' if worktree else ''}ShellCheck failed: {error}")
