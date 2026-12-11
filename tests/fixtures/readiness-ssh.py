"""Return independently framed readiness output for host wiring tests."""

import base64
import json
import os
from pathlib import Path
import sys

request = json.load(sys.stdin)
assert len(request) == 1 and request[0]["Kind"] == "session"
session = request[0]
args = [os.fsdecode(base64.b64decode(value)) for value in session["Args"]]
with Path(os.environ["READINESS_CALLS"]).open("a") as stream:
    print(repr(args), file=stream)
Path(os.environ["READINESS_PAYLOAD"]).write_bytes(base64.b64decode(session["Input"]))
reply = os.environ["READINESS_REPLY"]
if os.environ.get("READINESS_RUNTIME") == "true":
    if any(value.endswith("/Dockerfile") for value in args):
        reply = "mount:3\n"
    elif any(value.endswith("/.github/workflows") for value in args):
        reply = "mount:1\n"
status = int(os.environ.get("READINESS_STATUS", "0"))
if os.environ.get("READINESS_MALFORMED") == "true":
    print(reply, end="")
else:
    record = {"Kind": "session", "Exit": 0}
    if reply:
        record["Output"] = base64.b64encode(os.fsencode(reply)).decode()
    print(json.dumps(record, separators=(",", ":")))
sys.exit(status)
