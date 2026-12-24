#!/usr/bin/env python3
"""Validate confinement and compile the isolated snapshot using the local toolchain."""

import argparse
from pathlib import Path
import os
import subprocess

parser = argparse.ArgumentParser(allow_abbrev=False)
parser.add_argument("run", choices=["run"])
parser.add_argument("--rm", action="store_true", required=True)
for key, value in (
    ("userns", "keep-id"),
    ("cap-drop", "ALL"),
    ("security-opt", "no-new-privileges"),
):
    parser.add_argument("--" + key, required=True, choices=[value])
parser.add_argument(
    "-e", action="append", choices=["HOME=/tmp", "GOPATH=/tmp/go", "GOCACHE=/tmp/go-cache"]
)
parser.add_argument("-v", action="append", required=True)
parser.add_argument("image")
parser.add_argument("command", nargs=argparse.REMAINDER)
args = parser.parse_args()
mounts = {target: Path(source) for source, target in (v.split(":/", 1) for v in args.v)}
assert len(args.v) == 2 and set(mounts) == {"work:ro,Z", "output:rw,Z"}
source = mounts["work:ro,Z"]
output = mounts["output:rw,Z"]
assert source.is_dir() and output.is_dir()
expected = os.getenv("GO_BUILD_EXPECTED_IMAGE")
if not expected:
    series = subprocess.check_output(["bash", source / "scripts/go-series.sh"], text=True).strip()
    expected = f"docker.io/library/golang:{series}-trixie"
assert args.image == expected
command, script, option, target, destination = args.command
assert [command, script, option, destination] == [
    "bash",
    "/work/scripts/build-programs.sh",
    "--compile",
    "/output",
]
if trace := os.getenv("GO_BUILD_CONTAINER_TRACE"):
    with open(trace, "a") as stream:
        print(target, file=stream)
os.execlp(
    "bash", "bash", str(source / "scripts/build-programs.sh"), "--compile", target, str(output)
)
