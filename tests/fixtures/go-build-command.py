#!/usr/bin/env python3
"""Record target selection and stamp each fake build output."""

import os
from pathlib import Path
import sys

env = os.environ
args = sys.argv[1:]
if args == ["env", "GOVERSION"]:
    print(f"go{env['GO_BUILD_SERIES']}.1")
    sys.exit()
assert (
    args[0] == "build"
    and env["CGO_ENABLED"] == "0"
    and env["GOTOOLCHAIN"] == "local"
    and env["GOWORK"] == "off"
)
target = env["GOOS"] + "-" + env["GOARCH"]
program = args[-1]
with open(env["GO_BUILD_TRACE"], "a") as stream:
    print(target, program, file=stream)
if program == "./host/core/cmd/jailbox-core" and target == env.get("GO_BUILD_FAIL_TARGET"):
    sys.exit(42)
path = Path(args[args.index("-o") + 1])
path.write_text(f"{target} {program} {env['GO_BUILD_MARKER']}\n")
path.chmod(0o755)
