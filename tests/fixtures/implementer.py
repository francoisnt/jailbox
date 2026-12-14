#!/usr/bin/env python3
"""Stand in for Codex without model or network access."""

import json
from pathlib import Path
import sys
import time

args = sys.argv[1:]
prompt = sys.stdin.read()
if prompt == "startup failure":
    sys.exit(2)
print(
    json.dumps({"type": "thread.started", "thread_id": "11111111-2222-3333-4444-555555555555"}),
    flush=True,
)
reply = Path(args[args.index("-o") + 1])
if prompt != "empty":
    reply.write_text(json.dumps([args, prompt]))
if prompt == "wait":
    deadline = time.monotonic() + 10
    while not Path("release").exists():
        if time.monotonic() > deadline:
            sys.exit(1)
        time.sleep(0.02)
if prompt == "fail":
    sys.exit(17)
