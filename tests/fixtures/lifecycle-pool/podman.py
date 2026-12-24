#!/usr/bin/env python3
"""Reject unexpected mutations while exercising real matrix preparation."""

import json
import os
from pathlib import Path
import sys

args = sys.argv[1:]
if args == ["image", "exists", "jailbox-test-debian"]:
    sys.exit(int(os.getenv("POOL_IMAGE_STATUS", "0")))
if args == ["info", "--format", "{{.Host.Arch}}"]:
    print("amd64")
elif args[:4] == ["build", "-t", "jailbox-wrapper-proxy", "-f"]:
    context = Path(args[-1])
    assert args[4:-1] == [str(context / "Containerfile"), "--build-arg", "JAILBOX_VERSION=dev"]
    assert (
        os.access(context / "jailbox-container", os.X_OK) and (context / "tinyproxy.conf").is_file()
    )
    sys.exit(int(os.getenv("POOL_TEST_PROXY_BUILD_STATUS", "0")))
elif args[1:2] == ["exists"]:
    sys.exit(1)
elif args == ["network", "ls", "--format", "{{.Name}}"]:
    print("podman")
elif args[:2] == ["network", "inspect"]:
    print(
        json.dumps(
            [
                {
                    "subnets": [
                        {"subnet": f"10.240.{i + 1}.0/24"}
                        for i in range(int(os.getenv("OCCUPIED", "0")))
                    ]
                }
            ]
        )
    )
else:
    raise ValueError(args)
