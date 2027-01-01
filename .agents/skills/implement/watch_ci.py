#!/usr/bin/env python3
"""Wait for the newest CI run of a commit on a branch, stopping at its first failed job.

Usage: watch_ci.py OWNER/REPO BRANCH COMMIT_SHA [--once] [--workflow FILE]

Exits 0 when the run succeeds, 1 when a job fails, 2 when the outcome is
unknown, and 3 when the run ends without success but no job failed, such as a
cancelled run or a job that never got a runner. --once reports the current
state without waiting (2 if still running). --workflow names another workflow
file. For macos-checks.yml, 1 means the tests themselves failed. A failure in
another step, such as setup or log upload, exits 3.
"""

import argparse
import json
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

# Two requests per poll at most; GitHub allows 60 per hour without credentials.
POLL_SECONDS = 150
MAX_ERRORS = 10
START_POLLS = 8
NOT_FAILED = ("success", "skipped", "neutral", "cancelled")
# This job only summarizes the others, so it also fails when they are cancelled.
SUMMARY_JOB = "PR gates"
MACOS_WORKFLOW = "macos-checks.yml"
MACOS_TEST_STEP = "Run portable gate"
EXIT_CODES = {"passed": 0, "failed": 1, "unsuccessful": 3}


def get(repo, path):
    request = urllib.request.Request(
        f"https://api.github.com/repos/{repo}/actions/{path}",
        headers={"Accept": "application/vnd.github+json", "User-Agent": "ci-watcher"},
    )
    with urllib.request.urlopen(request, timeout=30) as response:
        return json.load(response)


def step_names(job):
    return [s["name"] for s in job.get("steps", []) if s["conclusion"] == "failure"]


def poll(repo, branch, sha, workflow):
    """Return (state, report), where state is absent, running or an EXIT_CODES key."""
    query = urllib.parse.urlencode({"branch": branch, "head_sha": sha, "per_page": 1})
    runs = get(repo, f"workflows/{workflow}/runs?{query}")["workflow_runs"]
    if not runs:
        return "absent", "No CI run for this commit yet"
    run = runs[0]
    jobs = get(repo, f"runs/{run['id']}/jobs?per_page=100")["jobs"]
    completed = [j for j in jobs if j["status"] == "completed"]
    # GitHub gives up on a job when no runner becomes available. Nothing was tested.
    unstarted = [
        j
        for j in completed
        if j["conclusion"] in ("cancelled", "failure")
        and not j.get("runner_name")
        and not j.get("steps")
    ]
    failed = [
        j
        for j in completed
        if j["conclusion"] not in NOT_FAILED and j["name"] != SUMMARY_JOB and j not in unstarted
    ]
    # The macOS run must not block work unless its tests failed.
    untested = []
    if workflow == MACOS_WORKFLOW:
        untested = [
            j
            for j in failed
            if j["conclusion"] == "failure" and MACOS_TEST_STEP not in step_names(j)
        ]
        failed = [j for j in failed if j not in untested]
    cancelled = [j for j in completed if j["conclusion"] == "cancelled" and j not in unstarted]
    lines = [f"{run['html_url']}: {len(completed)}/{len(jobs)} known jobs done"]
    for job in failed + cancelled:
        lines.append(f"{job['conclusion']}: {job['name']} [{'; '.join(step_names(job))}]")
    for job in untested:
        lines.append(f"failed outside the tests: {job['name']} [{'; '.join(step_names(job))}]")
    lines.extend(f"never started: {job['name']}" for job in unstarted)
    report = "\n".join(lines)
    if failed:
        return "failed", report
    if run["status"] != "completed":
        return "running", report
    return ("passed" if run["conclusion"] == "success" else "unsuccessful"), report


def rate_limit_wait(error):
    """Return seconds until an exhausted API quota resets, or None."""
    if not isinstance(error, urllib.error.HTTPError) or error.code not in (403, 429):
        return None
    if error.headers.get("X-RateLimit-Remaining") != "0":
        return None
    reset = int(error.headers.get("X-RateLimit-Reset", "0"))
    return min(3600, max(POLL_SECONDS, reset - time.time() + 5))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("repo")
    parser.add_argument("branch")
    parser.add_argument("sha")
    parser.add_argument("--once", action="store_true")
    parser.add_argument("--workflow", default="pr-checks.yml")
    args = parser.parse_args()
    errors = absent = 0
    while True:
        delay = POLL_SECONDS
        try:
            state, report = poll(args.repo, args.branch, args.sha, args.workflow)
            errors = 0
        except (OSError, ValueError) as error:
            errors += 1
            state, report = "error", f"CI query failed: {error}"
            delay = rate_limit_wait(error) or delay
        print(report, flush=True)
        if state in EXIT_CODES:
            return EXIT_CODES[state]
        absent += state == "absent"
        if args.once or errors >= MAX_ERRORS or absent >= START_POLLS:
            return 2
        time.sleep(delay)


if __name__ == "__main__":
    sys.exit(main())
