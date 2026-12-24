#!/usr/bin/env python3
import os
from pathlib import Path
import sys

name = Path(sys.argv[0]).name
trace = Path(os.environ["SMOKE_TRACE"])
with trace.open("a") as f:
    print(name, *sys.argv[1:], file=f)
if name == "cli":
    trace.with_suffix(".settings").write_bytes(sys.stdin.buffer.read())
    sys.exit(int(os.getenv("SMOKE_EXEC_STATUS", 0)))
trace.with_suffix(".argv").write_bytes(b"\0".join(os.fsencode(a) for a in sys.argv[1:]))
print("editor stdout")
print("editor stderr", file=sys.stderr)
sys.exit(int(os.getenv("SMOKE_EDITOR_STATUS", 0)))
