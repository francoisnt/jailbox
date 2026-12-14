#!/usr/bin/env python3
"""Run one Codex turn under setsid, preserving evidence across lead restarts."""

import argparse
import fcntl
import json
from pathlib import Path
import platform
import re
import shlex
import shutil
import subprocess
import sys
import time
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


def find_codex():
    installed = shutil.which("codex")
    if installed:
        return installed

    system = platform.system().lower()
    machine = platform.machine().lower()
    arch = {"arm64": "aarch64", "amd64": "x86_64"}.get(machine, machine)
    for editor in (".vscodium-server", ".vscode-server", ".vscodium", ".vscode"):
        extensions = Path.home() / editor / "extensions"
        candidates = []
        for folder in extensions.glob("openai.chatgpt-*"):
            match = re.fullmatch(r"openai[.]chatgpt-(\d+[.]\d+[.]\d+)(?:-.*)?", folder.name)
            if match:
                candidates.append((tuple(map(int, match[1].split("."))), folder))
        for _, folder in sorted(candidates, reverse=True):
            binary = folder / "bin" / f"{system}-{arch}" / "codex"
            if shutil.which(str(binary)):
                return str(binary)
    raise ValueError("Codex CLI unavailable. Install Codex or add its directory to PATH.")


def source_path(value):
    """Only display recognizable project files inside this checkout."""
    if not isinstance(value, str) or len(value) > 512:
        return None
    root = Path.cwd()
    path = root / value
    try:
        relative = path.relative_to(root).as_posix()
        if relative.startswith("testlog/") or not all(
            re.fullmatch(r"[a-zA-Z0-9_-][a-zA-Z0-9_.-]*", part) for part in relative.split("/")
        ):
            return None
        if path.suffix not in (".sh", ".go", ".py", ".md") and relative not in (
            "tests/run",
            "src/jailbox",
            "Containerfile",
        ):
            return None
        if path.resolve() == path and path.is_file():
            return relative
    except (ValueError, OSError, RuntimeError):
        pass
    return None


def command_label(command):
    # Show only known operations, never general shell arguments or output.
    try:
        tokens = shlex.split(command)
        if (
            len(tokens) >= 3
            and Path(tokens[0]).name in ("sh", "bash", "zsh")
            and tokens[1] in ("-c", "-lc")
        ):
            command = tokens[2]
            tokens = shlex.split(command)
    except ValueError:
        return "command"
    if not tokens or any(c in command for c in ";&|<>\n"):
        return "command"
    name = tokens[0].removeprefix("./")
    if name in ("cat", "head", "tail", "sed") and len(tokens) > 1:
        path = source_path(tokens[-1])
        if path:
            return f"read {path}"
    if tokens[:3] == ["git", "diff", "--stat"]:
        return "git diff --stat"
    operations = {
        "git": ("diff", "status", "log", "show"),
        "go": ("build", "test", "vet"),
        "tests/run": ("dev",),
        "ruff": ("check", "format"),
    }
    if name in operations:
        if len(tokens) > 1 and tokens[1] in operations[name]:
            return f"{name} {tokens[1]}"
        return name
    if name in ("rg", "grep", "find"):
        return f"search ({name})"
    if name in ("python3", "shellcheck", "ls", "head", "tail", "cat", "sed", "wc"):
        return name
    return "command"


def activity(line):
    try:
        event = json.loads(line)
    except ValueError:
        return None
    if not isinstance(event, dict):
        return None
    item = event.get("item")
    phase = event.get("type")
    if not isinstance(item, dict) or phase not in ("item.started", "item.completed"):
        return None
    kind = item.get("type")
    if kind == "command_execution":
        label = command_label(str(item.get("command", "")))
    elif kind == "file_change":
        label = "file edit"
        changes = item.get("changes")
        if isinstance(changes, list) and changes:
            paths = [source_path(c.get("path")) for c in changes if isinstance(c, dict)]
            visible = [path for path in paths if path]
            if visible:
                label += " " + ", ".join(visible[:3])
            remaining = len(changes) - min(3, len(visible))
            if remaining:
                label += f" (+{remaining})"
    elif kind == "mcp_tool_call":
        label = "MCP tool"
    elif kind == "web_search":
        label = "web search"
    elif kind == "agent_message" and phase == "item.completed":
        return "Implementer sent an update"
    else:
        return None
    if phase == "item.started":
        return f"Started {label}"
    failed = item.get("status") == "failed" or item.get("exit_code") not in (None, 0)
    if failed:
        return f"Failed {label}"
    # General tools can also exit successfully for help, version or compile-only flags.
    if label == "tests/run dev" and item.get("exit_code") == 0:
        return f"Passed {label}"
    return f"Finished {label}"


def latest(run):
    return max((int(p.name[5:]) for p in run.glob("turn-[0-9]*")), default=0)


def watch(run):
    # Read the log independently so disconnecting never breaks Codex's stdout.
    number = latest(run)
    if not number:
        raise ValueError("No turn started")
    turn = run / f"turn-{number}"
    print(f"Watching {turn}", flush=True)
    with (run / "lock").open("rb") as lock, (turn / "events.jsonl").open("rb") as events:
        replay = events.seek(0, 2)
        events.seek(0)
        pending = b""
        while True:
            try:
                fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
                fcntl.flock(lock, fcntl.LOCK_UN)
                done = True
            except BlockingIOError:
                done = latest(run) != number
            for chunk in events:
                replay -= len(chunk)
                pending += chunk
                if pending.endswith(b"\n"):
                    message = activity(pending)
                    if message:
                        stamp = "replayed" if replay >= 0 else time.strftime("%H:%M:%S")
                        print(f"{stamp}  {message}", flush=True)
                    pending = b""
            if done:
                return result(turn)
            time.sleep(0.5)


def execute(run, turn, number, lock):
    model = (run / "model").read_text().strip()
    if not model or len(model.split()) != 1:
        raise ValueError("Missing or invalid saved model")
    args = [find_codex(), "exec"]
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
    parser.add_argument("action", choices=["init", "run", "status", "watch"])
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9]+(?:\.[0-9]+)*", args.plan):
        parser.error("expected a numeric plan such as 10.9.2")
    run = Path("testlog") / f"implement-{args.plan}"
    if args.action == "init":
        initialize(run)
        return 0

    if args.action == "watch":
        return watch(run)

    with (run / "lock").open("a") as lock:
        try:
            mode = fcntl.LOCK_SH if args.action == "status" else fcntl.LOCK_EX
            fcntl.flock(lock, mode | fcntl.LOCK_NB)
        except BlockingIOError:
            print(f"{run} has a live turn. Wait before continuing.")
            return 2
        last = latest(run)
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
    except KeyboardInterrupt:
        sys.exit(130)
    except (OSError, ValueError) as error:
        sys.exit(str(error))
