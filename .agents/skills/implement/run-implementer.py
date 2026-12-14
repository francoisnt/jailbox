#!/usr/bin/env python3
"""Run one Codex turn under setsid, preserving evidence across lead restarts."""

import argparse
import fcntl
import json
from pathlib import Path
import re
import shutil
import subprocess
import sys
from uuid import UUID


def initialize(run):
    skill = Path(__file__).with_name("SKILL.md").read_text()
    (model,) = re.findall(r"^\*\*Implementer model for new runs:\*\* `([^\s`]+)`$", skill, re.M)
    run.mkdir(mode=0o700, parents=True, exist_ok=False)
    (run / "model").write_text(model + "\n")
    print(f"Created {run} for {model}")


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # argparse normally exits 2, reserved here for a live turn.
        self.exit(1, f"{self.prog}: {message}\n")


def first_thread(run, number):
    for index in range(1, number):
        turn = run / f"turn-{index}"
        if (turn / "launch-error").exists():
            continue
        with (turn / "events.jsonl").open() as events:
            for line in events:
                event = json.loads(line)
                if event.get("type") == "thread.started":
                    return str(UUID(str(event.get("thread_id"))))
                if event.get("type") != "error":
                    raise ValueError(f"Unexpected event before thread start in {turn}")
        # Only retry a confirmed startup failure. An interruption may have
        # lost the event identifying an existing conversation.
        status = turn / "status"
        if not status.exists() or int(status.read_text()) <= 0 or (turn / "reply.md").exists():
            raise ValueError(f"Cannot verify the original thread. Inspect {turn}.")
    return None


def result(turn):
    if (turn / "launch-error").exists():
        raise ValueError((turn / "launch-error").read_text())
    status = turn / "status"
    if not status.exists():
        print(f"{turn} interrupted or never started")
        return 4
    code = int(status.read_text())
    if code:
        print(f"{turn} failed with exit status {code}")
        return 3
    reply = turn / "reply.md"
    if not reply.is_file() or not reply.read_bytes().strip():
        print(f"{turn} exited successfully without a reply")
        return 5
    print(f"Completed {reply}")
    return 0


def execute(run, turn, number, lock):
    model = (run / "model").read_text().strip()
    if not model or len(model.split()) != 1:
        raise ValueError("Missing or invalid saved model")
    codex = shutil.which("codex")
    if not codex:
        raise ValueError("Codex CLI missing from PATH. Add its directory and retry.")
    args = [codex, "exec"]
    thread = first_thread(run, number)
    if thread:
        args.extend(["resume", thread])
    args.extend(
        [
            "--model",
            model,
            "-c",
            'sandbox_mode="workspace-write"',
            "-c",
            "project_doc_max_bytes=131072",
            "--json",
            "-o",
            str(turn / "reply.md"),
            "-",
        ]
    )

    prompt = run / "prompt.md"
    if not prompt.read_bytes().strip():
        raise ValueError("Empty prompt")
    turn.mkdir(mode=0o700)
    prompt.rename(turn / "prompt.md")
    with (
        (turn / "prompt.md").open("rb") as source,
        (turn / "events.jsonl").open("xb") as events,
        (turn / "stderr.log").open("xb") as errors,
    ):
        # The child keeps the lock if the supervisor is killed mid-turn.
        try:
            child = subprocess.Popen(
                args, stdin=source, stdout=events, stderr=errors, pass_fds=(lock.fileno(),)
            )
        except OSError as error:
            (turn / "launch-error").write_text(str(error))
            raise
        with child:
            (turn / "pid").write_text(f"{child.pid}\n")
            code = child.wait()
    status = turn / "status.tmp"
    status.write_text(f"{code if code >= 0 else 128 - code}\n")
    status.replace(turn / "status")


def main():
    parser = Parser(description=__doc__)
    parser.add_argument("plan")
    parser.add_argument("action", choices=["init", "run", "status"])
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9]+(?:\.[0-9]+)*", args.plan):
        parser.error("expected a numeric plan such as 10.9.2")
    run = Path("testlog") / f"implement-{args.plan}"
    if args.action == "init":
        initialize(run)
        return 0

    with (run / "lock").open("a") as lock:
        try:
            mode = fcntl.LOCK_SH if args.action == "status" else fcntl.LOCK_EX
            fcntl.flock(lock, mode | fcntl.LOCK_NB)
        except BlockingIOError:
            print(f"{run} has a live turn. Wait before continuing.")
            return 2
        last = max((int(p.name[5:]) for p in run.glob("turn-[0-9]*")), default=0)
        if args.action == "status":
            if not last:
                raise ValueError("No turn started")
            return result(run / f"turn-{last}")
        turn = run / f"turn-{last + 1}"
        execute(run, turn, last + 1, lock)
        return result(turn)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError) as error:
        sys.exit(str(error))
