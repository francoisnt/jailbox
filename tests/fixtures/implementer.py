#!/usr/bin/env python3
"""Stand in for the Claude and Codex CLIs without model or network access."""

import json
from pathlib import Path
import sys
import time

THREAD = "11111111-2222-3333-4444-555555555555"
RENEWAL = 4000000000
CLI = Path(sys.argv[0])
CLAUDE = CLI.name == "claude"
args = sys.argv[1:]


def emit(event):
    print(json.dumps(event), flush=True)


def claude_message(role, **block):
    emit({"type": role, "message": {"content": [block]}})


if args == ["debug", "models"]:
    models = [("old", 7, "list"), ("newest", 2, "list"), ("internal", 1, "hide")]
    emit({"models": [dict(zip(("slug", "priority", "visibility"), m)) for m in models]})
    sys.exit()
if args == ["app-server"]:
    for line in sys.stdin:
        if json.loads(line).get("id") == 2:
            limited = (CLI.parent / "limited").exists()
            window = {"usedPercent": 100 if limited else 40, "resetsAt": RENEWAL}
            limits = {"primary": window, "secondary": None}
            emit({"method": "unrelated"})
            emit({"id": 2, "result": {"ordinaryUsageAllowed": not limited, "rateLimits": limits}})
    sys.exit()
prompt = sys.stdin.read()
if prompt == "startup failure":
    if not CLAUDE:
        Path(args[args.index("-o") + 1]).touch()
    sys.exit(2)
if CLAUDE:
    emit({"type": "system", "subtype": "init", "session_id": THREAD})
else:
    emit({"type": "thread.started", "thread_id": THREAD})
if prompt in ("activity", "wait") and CLAUDE:
    for number, (tool, given, failed) in enumerate(
        [
            ("Bash", {"command": "git diff PRIVATE"}, False),
            ("Edit", {"file_path": "PRIVATE", "new_string": "PRIVATE"}, False),
            ("Bash", {"command": "PRIVATE"}, True),
            ("Bash", {"command": "tests/run dev", "run_in_background": True}, False),
        ]
    ):
        claude_message("assistant", type="tool_use", id=number, name=tool, input=given)
        claude_message(
            "user", type="tool_result", tool_use_id=number, is_error=failed, content="PRIVATE"
        )
    claude_message("assistant", type="text", text="PRIVATE")
elif prompt in ("activity", "wait"):
    for phase, item in [
        ("started", {"type": "command_execution", "command": "bash -lc 'git diff PRIVATE'"}),
        ("completed", {"type": "file_change", "changes": [{"path": "PRIVATE"}]}),
        (
            "completed",
            {
                "type": "command_execution",
                "command": "PRIVATE",
                "exit_code": 2,
                "aggregated_output": "PRIVATE",
            },
        ),
        ("started", {"type": "mcp_tool_call", "tool": "PRIVATE", "arguments": "PRIVATE"}),
        ("completed", {"type": "agent_message", "text": "PRIVATE"}),
    ]:
        emit({"type": "item." + phase, "item": item})
if prompt in ("limit", "unknown limit"):
    (CLI.parent / "limited").touch()
    if CLAUDE and prompt == "limit":
        info = {"status": "rejected", "resetsAt": RENEWAL}
        emit({"type": "rate_limit_event", "rate_limit_info": info})
    if CLAUDE:
        emit({"type": "result", "is_error": True, "api_error_status": 429, "result": "limit"})
    sys.exit(1)
reply = json.dumps([args, prompt, str(Path.cwd())])
if prompt == "wait":
    (CLI.parent / "waiting").touch()
    deadline = time.monotonic() + 10
    while not (CLI.parent / "release").exists():
        if time.monotonic() > deadline:
            sys.exit(1)
        time.sleep(0.02)
if CLAUDE:
    if prompt != "empty":
        emit({"type": "result", "is_error": prompt == "error", "result": reply})
elif prompt != "empty":
    Path(args[args.index("-o") + 1]).write_text(reply)
if prompt == "fail":
    sys.exit(17)
