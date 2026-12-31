#!/usr/bin/env python3
"""Run the independent relay image preparation or end-to-end fixture suite."""

import argparse
from functools import partial
import os
from pathlib import Path
import signal
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from runner_log import ROOT, run_directory
from relay_fixture import (
    FixtureError,
    Interrupted,
    RelayFixture,
    ServerRepository,
    SIGNALS,
    write_file,
)
from relay_retained import REF_FORMAT, exercise_retained, host_snapshot, same_host
from relay_cancellation import exercise_cancellation
from relay_checks import exercise_checks
from relay_permissions import exercise_permissions_hooks
from relay_additional import (
    exercise_transports,
    exercise_project_config,
    exercise_push_rules,
    exercise_remotes,
    exercise_review,
    exercise_collision,
    exercise_review_cleanup,
    exercise_empty_uninstall,
    exercise_uninstall,
)


def smoke(fixture):
    project = fixture.new_project("smoke")
    write_file(project / "README", "relay fixture\n", 0o644)
    fixture.git("add", "README", cwd=project)
    fixture.git("commit", "-m", "Fixture", cwd=project)
    base = fixture.git("rev-parse", "HEAD", cwd=project).stdout.strip()
    fixture.git("remote", "add", "origin", fixture.ssh_url, cwd=project)
    fixture.git("remote", "add", "https-fixture", fixture.https_url, cwd=project)
    fixture.git("push", "-u", "origin", "main", cwd=project, timeout=30)
    fixture.git("push", "https-fixture", "main", cwd=project, timeout=30)
    repositories = (
        ServerRepository("ssh", "/srv/git/upstream.git", fixture.ssh_url),
        ServerRepository("https", "/srv/git/upstream.git", fixture.https_url),
    )

    def upstream_refs():
        return tuple(
            fixture.server_git(repo, "for-each-ref", f"--format={REF_FORMAT}").stdout
            for repo in repositories
        )

    def assert_remote(remote):
        result = fixture.git("ls-remote", remote, "refs/heads/main", cwd=project, timeout=15)
        if result.stdout.strip() != f"{base}\trefs/heads/main":
            raise FixtureError(f"unexpected server ref for {remote}")

    assert_remote("origin")
    assert_remote("https-fixture")
    host, remote = host_snapshot(fixture, project), upstream_refs()
    fixture.run("ssh-add", "-D")
    rejected = fixture.git("ls-remote", "origin", cwd=project, timeout=15, check=False)
    if rejected.returncode == 0 or "Permission denied (publickey)" not in rejected.stderr:
        raise FixtureError("SSH remote did not refuse absent agent credential")
    same_host(host, host_snapshot(fixture, project))
    if upstream_refs() != remote:
        raise FixtureError("refused SSH authentication changed server refs")
    fixture.load_ssh_key()
    assert_remote("origin")
    fixture.store.unlink()
    rejected = fixture.git("ls-remote", "https-fixture", cwd=project, timeout=15, check=False)
    if rejected.returncode == 0 or not any(
        message in rejected.stderr
        for message in (
            "could not read Username",
            "unable to get password",
            "Authentication failed",
        )
    ):
        raise FixtureError("HTTPS remote did not refuse absent helper credential")
    same_host(host, host_snapshot(fixture, project))
    if upstream_refs() != remote:
        raise FixtureError("refused HTTPS authentication changed server refs")
    fixture.restore_https_credential()
    assert_remote("https-fixture")

    exercise_transports(fixture, project, repositories)


# Cases in run order, each with the CI shard that runs it. Every case creates its
# own project and server data except uninstall, which needs the projects left by
# UNINSTALL_CASES. Each shard ends by checking which review remotes remain
# registered, so keep its cases together. Balance shards by the logged case times.
SHARD_COUNT = 2
UNINSTALL_CASES = (exercise_remotes, exercise_review)
CASES = (
    (1, "authenticated host and sandbox transports", smoke),
    (1, "configured Git permission hooks", exercise_permissions_hooks),
    (1, "conditional HTTPS credentials and hook ownership", exercise_project_config),
    (1, "review remote cleanup with a checkout hook", exercise_review_cleanup),
    (1, "retained runtime relay contract", exercise_retained),
    (1, "relay transfer interruption", exercise_cancellation),
    (1, "uninstall without registered review remotes", exercise_empty_uninstall),
    (2, "check remote and commit hooks in both modes", exercise_checks),
    (2, "user-owned review remote collision", exercise_collision),
    (2, "history rewriting and push opt-ins", exercise_push_rules),
    (2, "remote refresh and retained clone", exercise_remotes),
    (2, "host review, pruning and linked worktree", exercise_review),
    (2, "uninstall decline and confirmation", exercise_uninstall),
)


def selected_cases(shard):
    """Return the cases of one INDEX/COUNT shard, or every case without one."""
    if not shard:
        return CASES
    if shard not in {f"{index}/{SHARD_COUNT}" for index in range(1, SHARD_COUNT + 1)}:
        raise ValueError(f"JAILBOX_RELAY_SHARD must be INDEX/{SHARD_COUNT}, not {shard!r}")
    return tuple(case for case in CASES if f"{case[0]}/{SHARD_COUNT}" == shard)


def run_cases(fixture, cases):
    results = {}
    for _, name, exercise in cases:
        arguments = [fixture]
        if exercise is exercise_uninstall:
            arguments.append(tuple(results[needed] for needed in UNINSTALL_CASES))
        results[exercise] = fixture.case(name, partial(exercise, *arguments))


def run_fixture(fixture, prepare_only, cases=CASES):
    status = 0
    try:
        fixture.setup()
        if prepare_only:
            fixture.case("prepare development and Git server images", fixture.prepare)
        else:
            fixture.case("install checkout", fixture.install)
            fixture.case("start SSH server and agent", fixture.setup_ssh)
            fixture.case("start HTTPS server and credential helper", fixture.setup_https)
            fixture.audit_auth = True
            run_cases(fixture, cases)
        fixture.check_interruption()
    except Exception as error:
        status = error.status if isinstance(error, Interrupted) else 1
        fixture.log(f"FAIL: {type(error).__name__}: {error}")
    finally:
        if not status and fixture.interruption:
            status = 128 + fixture.interruption
        try:
            if not fixture.cleanup(status != 0) and status == 0:
                status = 1
        except Exception as error:
            fixture.log(f"Cleanup failed: {type(error).__name__}: {error}")
            status = status or 1
    if not status and fixture.interruption:
        status = 128 + fixture.interruption
    return status


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--log-dir", type=Path)
    parser.add_argument("--prepare-only", action="store_true")
    args = parser.parse_args()
    try:
        cases = selected_cases(os.environ.get("JAILBOX_RELAY_SHARD", ""))
    except ValueError as error:
        parser.error(str(error))
    if args.log_dir is None:
        suite = "prepare" if args.prepare_only else "system"
        args.log_dir = run_directory(ROOT) / "relay" / suite
        args.log_dir.mkdir(parents=True, exist_ok=True)
    fixture = RelayFixture(args.log_dir, os.environ.copy())
    for sig in SIGNALS:
        signal.signal(sig, fixture.interrupted)
    return run_fixture(fixture, args.prepare_only, cases)


if __name__ == "__main__":
    sys.exit(main())
