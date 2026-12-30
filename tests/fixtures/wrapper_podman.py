#!/usr/bin/env python3
import os
from pathlib import Path
import sys
import json
import runpy

args = sys.argv[1:]
root = Path(os.environ["WRAPPER_FIXTURE"])
if args[0] == "build":
    if "Containerfile.wrapper" in " ".join(args):
        ctx = Path(args[-1])
        assert args[args.index("--arch") + 1] == "arm64" and "JAILBOX_VERSION=dev" in args
        assert (ctx / "jailbox-container").read_bytes() == (
            Path(os.environ["SOURCE"]) / "cmd/jailcore/internal/resources/_assets/linux-arm64"
        ).read_bytes()
        with (root / "builds").open("a") as log:
            print("wrapper", file=log)
        if os.getenv("BUILD_FAILURE"):
            sys.exit(7)
    else:
        (root / "image").write_text(args[2])
elif args[:2] == ["image", "inspect"]:
    print(json.dumps([{"Id": f"{1:064d}", "Architecture": "arm64"}]))
elif args[0] == "run":
    (root / "container").write_text(args[3])
else:
    runpy.run_path(str(Path(os.environ["SOURCE"]) / "tests/fixtures/readiness_ssh.py"))
