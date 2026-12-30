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
    args[0] in ("build", "test")
    and env["CGO_ENABLED"] == "0"
    and env["GOTOOLCHAIN"] == "local"
    and env["GOWORK"] == "off"
)
path = Path(args[args.index("-o") + 1])
if "-tags" in args:
    assets = Path("cmd/jailcore/internal/resources/_assets")
    path.write_bytes(
        (assets / "Containerfile.wrapper").read_bytes() + (assets / "linux-arm64").read_bytes()
    )
    sys.exit()
target = env["GOOS"] + "-" + env["GOARCH"]
program = args[-1]
with open(env["GO_BUILD_TRACE"], "a") as stream:
    print(target, program, file=stream)
if program == "./cmd/jailcore":
    assets = Path("cmd/jailcore/internal/resources/_assets")
    for arch in ("amd64", "arm64"):
        assert (
            assets / f"linux-{arch}"
        ).read_text() == f"linux-{arch} ./cmd/jailbox-container {env['GO_BUILD_MARKER']}\n"
    assert "FROM alpine:" in (assets / "Containerfile").read_text()
if program == "./cmd/jailbox":
    assert (
        "FROM docker.io/library/debian:"
        in Path("cmd/jailbox/_assets/Containerfile.template").read_text()
    )
if program == "./cmd/jailcore" and target == env.get("GO_BUILD_FAIL_TARGET"):
    sys.exit(42)
path.write_text(f"{target} {program} {env['GO_BUILD_MARKER']}\n")
path.chmod(0o755)
