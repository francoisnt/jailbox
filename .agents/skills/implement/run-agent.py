#!/usr/bin/env python3
"""Run one implementer or reviewer turn under setsid.

SKILL.md chooses the Claude or Codex CLI and the model for each role. Evidence
stays in the run directory, so another lead can resume the run. A turn that
stops at a usage limit continues by itself once the limit renews.
"""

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
import threading
import time
from uuid import UUID


ROLES = ("implementer", "reviewer")
LIMITED = 6
RENEWAL_MARGIN = 60
RENEWAL_CHECK = 600
CONTINUE = "Your previous turn stopped at a usage limit, which has now renewed."


def latest_codex_model():
    """Return the model Codex itself ranks first among those it offers."""
    catalog = subprocess.run(
        [find_cli("codex"), "debug", "models"], capture_output=True, check=True, timeout=60
    )
    offered = [m for m in json.loads(catalog.stdout)["models"] if m["visibility"] == "list"]
    if not offered:
        raise ValueError("Codex offers no models")
    return min(offered, key=lambda m: m["priority"])["slug"]


def configured_agents():
    skill = Path(__file__).with_name("SKILL.md").read_text()
    agents = {}
    for role in ROLES:
        setting = rf"^\*\*{role.capitalize()} for new runs:\*\* `(claude|codex) ([^\s`]+)`$"
        found = re.findall(setting, skill, re.M)
        if len(found) != 1:
            raise ValueError(f"SKILL.md needs one valid `{role.capitalize()} for new runs` line")
        cli, model = found[0]
        find_cli(cli)
        if model == "latest":
            if cli != "codex":
                raise ValueError("Only codex supports `latest`. Name the Claude model.")
            model = latest_codex_model()
        agents[role] = (cli, model)
    if agents["reviewer"][0] == "claude":
        find_bwrap()
    return agents


def initialize(run):
    agents = configured_agents()
    run.mkdir(mode=0o700, parents=True, exist_ok=False)
    for role, agent in agents.items():
        (run / role).mkdir(mode=0o700)
        (run / role / "agent").write_text(" ".join(agent) + "\n")
        print(f"Created {run / role} for {' '.join(agent)}")
    (run / "reviewer" / "workspace").mkdir(mode=0o700)


class Parser(argparse.ArgumentParser):
    def error(self, message):
        # argparse normally exits 2, reserved here for a live turn.
        self.exit(1, f"{self.prog}: {message}\n")


def thread_id(event):
    if event.get("type") == "thread.started":
        return event.get("thread_id")
    if event.get("type") == "system" and event.get("subtype") == "init":
        return event.get("session_id")
    return None


def first_thread(run, number):
    for index in range(1, number):
        turn = run / f"turn-{index}"
        if (turn / "launch-error").exists():
            continue
        with (turn / "events.jsonl").open() as events:
            for line in events:
                event = json.loads(line)
                thread = thread_id(event)
                if thread:
                    return str(UUID(str(thread)))
                if event.get("type") not in ("error", "system"):
                    raise ValueError(f"Unexpected event before thread start in {turn}")
        # Only retry a confirmed startup failure. An interruption may have
        # lost the event identifying an existing conversation.
        status = turn / "status"
        if not status.exists() or int(status.read_text()) <= 0 or has_reply(turn):
            raise ValueError(f"Cannot verify the original thread. Inspect {turn}.")
    return None


def has_reply(turn):
    # Codex can leave an empty file when it fails to start.
    reply = turn / "reply.md"
    return reply.is_file() and bool(reply.read_bytes().strip())


def result(turn):
    if (turn / "launch-error").exists():
        raise ValueError((turn / "launch-error").read_text())
    if (turn / "limit").exists():
        print(f"{turn} stopped at a usage limit. {renewal(turn)}")
        return LIMITED
    status = turn / "status"
    if not status.exists():
        print(f"{turn} interrupted or never started")
        return 4
    code = int(status.read_text())
    if code:
        print(f"{turn} failed with exit status {code}")
        return 3
    if not has_reply(turn):
        print(f"{turn} exited successfully without a reply")
        return 5
    print(f"Completed {turn / 'reply.md'}")
    return 0


def find_cli(name):
    installed = shutil.which(name)
    if installed:
        return installed

    system = platform.system().lower()
    machine = platform.machine().lower()
    arch = {"arm64": "aarch64", "amd64": "x86_64"}.get(machine, machine)
    extension, binary_path = {
        "claude": ("anthropic.claude-code", Path("resources/native-binary/claude")),
        "codex": ("openai.chatgpt", Path("bin") / f"{system}-{arch}" / "codex"),
    }[name]
    for editor in (".vscodium-server", ".vscode-server", ".vscodium", ".vscode"):
        extensions = Path.home() / editor / "extensions"
        candidates = []
        for folder in extensions.glob(f"{extension}-*"):
            match = re.fullmatch(re.escape(extension) + r"-(\d+[.]\d+[.]\d+)(?:-.*)?", folder.name)
            if match:
                candidates.append((tuple(map(int, match[1].split("."))), folder))
        for _, folder in sorted(candidates, reverse=True):
            binary = folder / binary_path
            if shutil.which(str(binary)):
                return str(binary)
    raise ValueError(f"The {name} CLI is unavailable. Install it or add its directory to PATH.")


def find_bwrap():
    # Codex bundles the tool for systems that lack it.
    bundled = Path(find_cli("codex")).resolve().parent / "codex-resources" / "bwrap"
    found = shutil.which("bwrap") or shutil.which(str(bundled))
    if not found:
        raise ValueError("A Claude reviewer needs bwrap (bubblewrap) to stay read-only.")
    return found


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


def claude_events(event, open_tools):
    """Translate Claude tool calls and results into Codex-style item events."""
    message = event.get("message")
    content = message.get("content") if isinstance(message, dict) else None
    for block in content if isinstance(content, list) else []:
        if not isinstance(block, dict):
            continue
        if block.get("type") == "text" and event.get("type") == "assistant":
            yield {"type": "item.completed", "item": {"type": "agent_message"}}
        elif block.get("type") == "tool_use":
            name, args = str(block.get("name")), block.get("input")
            args = args if isinstance(args, dict) else {}
            if name == "Bash":
                item = {"type": "command_execution", "command": args.get("command", "")}
            elif name in ("Edit", "Write"):
                item = {"type": "file_change", "changes": [{"path": args.get("file_path")}]}
            elif name in ("WebSearch", "WebFetch"):
                item = {"type": "web_search"}
            else:
                continue
            # A background command returns before its outcome is known.
            if not args.get("run_in_background"):
                open_tools[block.get("id")] = item
            yield {"type": "item.started", "item": item}
        elif block.get("type") == "tool_result":
            item = open_tools.pop(block.get("tool_use_id"), None)
            if item:
                code = 1 if block.get("is_error") else 0
                yield {"type": "item.completed", "item": {**item, "exit_code": code}}


def activities(line, open_tools):
    try:
        event = json.loads(line)
    except ValueError:
        return
    if not isinstance(event, dict):
        return
    claude = event.get("type") in ("assistant", "user")
    for item in claude_events(event, open_tools) if claude else [event]:
        message = activity(item)
        if message:
            yield message


def activity(event):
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
        return "Agent sent an update"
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
    # Read the log independently so disconnecting never breaks the agent's stdout.
    number = latest(run)
    if not number:
        raise ValueError("No turn started")
    turn = run / f"turn-{number}"
    print(f"Watching {turn}", flush=True)
    with (run / "lock").open("rb") as lock, (turn / "events.jsonl").open("rb") as events:
        replay = events.seek(0, 2)
        events.seek(0)
        pending = b""
        open_tools = {}
        while True:
            try:
                fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
                fcntl.flock(lock, fcntl.LOCK_UN)
                done = True
            except BlockingIOError:
                done = latest(run) != number or (turn / "status").exists()
            for chunk in events:
                replay -= len(chunk)
                pending += chunk
                if pending.endswith(b"\n"):
                    for message in activities(pending, open_tools):
                        stamp = "replayed" if replay >= 0 else time.strftime("%H:%M:%S")
                        print(f"{stamp}  {message}", flush=True)
                    pending = b""
            if done:
                return result(turn)
            time.sleep(0.5)


def command(role, cli, model, thread, turn):
    """Return the agent's command line and working directory.

    A reviewer can write only to its workspace and temporary directories.
    """
    project, workspace = Path.cwd(), turn.parent.resolve() / "workspace"
    directory = workspace if role == "reviewer" else project
    if cli == "claude":
        args = [find_cli(cli), "-p", "--model", model, "--permission-mode", "auto"]
        # The lead owns commits and pushes.
        args += ["--disallowedTools", "Bash(git commit:*)", "Bash(git push:*)"]
        args += ["--strict-mcp-config", "--output-format", "stream-json", "--verbose"]
        args += ["--resume", thread] if thread else []
        if role == "reviewer":
            mounts = ["--dev-bind", "/", "/", "--ro-bind", str(project), str(project)]
            mounts += ["--bind", str(workspace), str(workspace)]
            args = [find_bwrap(), *mounts, "--", *args]
        return args, directory
    args = [find_cli(cli), "exec"] + (["resume", thread] if thread else [])
    # Codex limits writes to its working directory. Never let it retry a
    # blocked command outside that sandbox.
    args += ["--model", model, "-c", 'sandbox_mode="workspace-write"']
    args += ["-c", 'approval_policy="never"', "-c", "project_doc_max_bytes=131072"]
    return args + ["--json", "-o", str((turn / "reply.md").resolve()), "-"], directory


def codex_limit():
    """Ask Codex for its limit: None if usage is allowed, else the renewal time or 0."""
    requests = [
        {
            "id": 1,
            "method": "initialize",
            "params": {"clientInfo": {"name": "lead", "version": "0"}},
        },
        {"method": "initialized"},
        {"id": 2, "method": "account/rateLimits/read"},
    ]
    with subprocess.Popen(
        [find_cli("codex"), "app-server"],
        stdin=subprocess.PIPE,
        stdout=subprocess.PIPE,
        stderr=subprocess.DEVNULL,
        text=True,
    ) as server:
        timer = threading.Timer(30, server.kill)
        timer.start()
        try:
            server.stdin.write("".join(json.dumps(r) + "\n" for r in requests))
            server.stdin.flush()
            for line in server.stdout:
                reply = json.loads(line)
                if reply.get("id") == 2:
                    break
            else:
                raise ValueError("Codex did not report its usage limits")
        finally:
            timer.cancel()
            server.kill()
    if reply["result"]["ordinaryUsageAllowed"]:
        return None
    limits = reply["result"]["rateLimits"]
    windows = [w for w in (limits.get("primary"), limits.get("secondary")) if w]
    return max((w["resetsAt"] or 0 for w in windows if w["usedPercent"] >= 100), default=0)


def claude_limit(turn):
    """Read the limit from a failed Claude turn: None, the renewal time or 0."""
    limit = None
    with (turn / "events.jsonl").open() as events:
        for line in events:
            event = json.loads(line)
            info = event.get("rate_limit_info") or {}
            if info.get("status") == "rejected":
                limit = info.get("resetsAt") or 0
            elif event.get("api_error_status") == 429 and limit is None:
                limit = 0
    return limit


def record_limit(cli, turn):
    """Mark a failed turn that a usage limit stopped."""
    try:
        limit = codex_limit() if cli == "codex" else claude_limit(turn)
    except (OSError, ValueError, KeyError, TypeError) as error:
        print(f"Could not check the usage limit: {error}", file=sys.stderr)
        return
    if limit is not None:
        (turn / "limit").write_text(f"{int(limit)}\n")


def renewal(turn):
    limit = int((turn / "limit").read_text())
    if not limit:
        return "Its renewal time is unknown."
    return time.strftime("It renews at %Y-%m-%d %H:%M %Z.", time.localtime(limit))


def wait_for_renewal(cli, turn):
    """Wait until the limit renews, or until Codex allows usage again earlier."""
    # A stale renewal time must not cause rapid retries.
    until = max(int((turn / "limit").read_text()), time.time() + RENEWAL_CHECK) + RENEWAL_MARGIN
    print(f"Waiting to continue {turn}. {renewal(turn)}", flush=True)
    while time.time() < until:
        time.sleep(min(RENEWAL_CHECK, max(1, until - time.time())))
        try:
            if cli == "codex" and codex_limit() is None:
                return
        except (OSError, ValueError, KeyError, TypeError):
            pass


def write_continuation(run, turn):
    previous = (turn / "prompt.md").read_text()
    if not previous.startswith(CONTINUE):
        previous = (
            f"{CONTINUE} Check what is already done, then finish the request in "
            f"{(turn / 'prompt.md').resolve()}. Reply as it asks.\n"
        )
    (run / "prompt.md").write_text(previous)


def save_claude_reply(turn):
    """Claude reports its reply as the last event instead of writing a file."""
    with (turn / "events.jsonl").open() as events:
        for line in events:
            event = json.loads(line)
            if event.get("type") == "result" and not event.get("is_error"):
                (turn / "reply.md").write_text(str(event.get("result") or ""))


def execute(run, role, cli, model, number, lock):
    turn = run / f"turn-{number}"
    args, directory = command(role, cli, model, first_thread(run, number), turn)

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
                args,
                cwd=directory,
                stdin=source,
                stdout=events,
                stderr=errors,
                pass_fds=(lock.fileno(),),
            )
        except OSError as error:
            (turn / "launch-error").write_text(str(error))
            raise
        with child:
            (turn / "pid").write_text(f"{child.pid}\n")
            code = child.wait()
    if cli == "claude" and code == 0:
        save_claude_reply(turn)
    if code or not has_reply(turn):
        record_limit(cli, turn)
    status = turn / "status.tmp"
    status.write_text(f"{code if code >= 0 else 128 - code}\n")
    status.replace(turn / "status")
    return turn


def run_turn(run, role, lock):
    """Run the next turn, continuing after usage limits that name a renewal time."""
    cli, model = (run / "agent").read_text().split()
    while True:
        last = latest(run)
        turn = run / f"turn-{last}"
        if last and (turn / "limit").exists():
            if (turn / "limit").read_text().strip() != "0":
                wait_for_renewal(cli, turn)
            if not (run / "prompt.md").exists():
                write_continuation(run, turn)
        code = result(execute(run, role, cli, model, last + 1, lock))
        limit = run / f"turn-{last + 1}" / "limit"
        if code != LIMITED or limit.read_text().strip() == "0":
            return code


def busy(run):
    with (run / "lock").open("a") as lock:
        try:
            fcntl.flock(lock, fcntl.LOCK_SH | fcntl.LOCK_NB)
        except BlockingIOError:
            print(f"{run} has a live turn. Wait before continuing.")
            return True
    return False


def main():
    parser = Parser(description=__doc__)
    parser.add_argument("plan")
    parser.add_argument("action", choices=["init", "run", "status", "watch"])
    parser.add_argument("role", nargs="?", choices=ROLES)
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9]+(?:\.[0-9]+)*", args.plan):
        parser.error("expected a numeric plan such as 10.9.2")
    run = Path("testlog") / f"implement-{args.plan}"
    if (args.role is None) != (args.action == "init"):
        parser.error("name a role for every action except init")
    if args.action == "init":
        initialize(run)
        return 0
    # The reviewer must never read code the implementer is still changing.
    if args.action == "run" and any(busy(run / role) for role in ROLES if role != args.role):
        return 2
    run = run / args.role

    if args.action == "watch":
        return watch(run)

    with (run / "lock").open("a") as lock:
        try:
            mode = fcntl.LOCK_SH if args.action == "status" else fcntl.LOCK_EX
            fcntl.flock(lock, mode | fcntl.LOCK_NB)
        except BlockingIOError:
            print(f"{run} has a live turn. Wait before continuing.")
            limited = run / f"turn-{latest(run)}"
            if (limited / "limit").exists():
                print(f"It is waiting for a usage limit. {renewal(limited)}")
            return 2
        if args.action == "status":
            last = latest(run)
            if not last:
                raise ValueError("No turn started")
            return result(run / f"turn-{last}")
        return run_turn(run, args.role, lock)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except KeyboardInterrupt:
        sys.exit(130)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
