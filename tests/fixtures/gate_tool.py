"""Trace dispatcher calls without executing a build or touching host resources."""

import os
from pathlib import Path
import sys

env = os.environ
tool = Path(sys.argv[0])
name = tool.stem
args = sys.argv[1:]
if name == "uname":
    print(env.get("FIXTURE_HOST_OS", "Linux"))
    sys.exit()
if name == "git":
    assert args == ["--version"]
    print(env.get("FIXTURE_GIT_VERSION", "git version 2.34.0"))
    sys.exit(int(env.get("FIXTURE_GIT_STATUS", "0")))
if tool.parent.name != "bin":
    name = str(tool.relative_to(env["FIXTURE_TREE"]).with_suffix("")).removesuffix(".sh")
status = 0
if name == "scripts/build-programs":
    if args[0] in ("--wrapper-tests", "--matrix-core"):
        args = args[:1]
    status = int(env.get("FIXTURE_BUILD_STATUS", 0))
elif name == "go":
    if args[0] == "vet":
        name += "|" + env["GOOS"]
        status = int(env.get("FIXTURE_CROSS_VET_STATUS", 0))
    elif args[0] == "build" and env.get("GOOS") == "windows":
        status = int(env.get("FIXTURE_WINDOWS_BUILD_STATUS", 0))
with open(env["SUITE_TRACE"], "a") as stream:
    print(name + "|" + " ".join(args), file=stream)
sys.exit(status or int(env.get("FIXTURE_FAILED_SUITE") == name))
