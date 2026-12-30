"""Only allow the inventory probes expected by the public status command."""

import json
import os
import sys

env = os.environ
prefix = env["TEST_PREFIX"]
args = sys.argv[1:]
with open(env["TEST_CALLS"], "a") as log:
    print(*args, file=log)
if args == ["network", "ls", "--format", "json"]:
    if env["TEST_FAULT"] != "networks":
        networks = [
            {"name": name}
            for name in env["TEST_PRESENT"].split()
            if name.startswith(prefix + "-net")
        ]
        if other := env.get("TEST_OTHER_NETWORK"):
            networks.append({"name": "other-project"})
            os.unlink(other)
        print(json.dumps(networks))
        sys.exit()
elif (
    len(args) == 3
    and args[1] == "exists"
    and (args[0], args[2])
    in {
        ("container", prefix),
        ("container", prefix + "-proxy"),
        ("volume", prefix + "-home"),
    }
):
    name = args[2]
    if env["TEST_FAULT"] != name:
        sys.exit(int(name not in env["TEST_PRESENT"].split()))
elif args == ["container", "inspect", prefix]:
    if env["TEST_FAULT"] != "inspect":
        running = env["TEST_RUNNING"]
        if running in ("true", "false"):
            print('[{"Name":"%s","State":{"Running":%s}}]' % (prefix, running))
        else:
            print(running)
        sys.exit()
else:
    sys.exit("unexpected Podman operation")
sys.stdout.write(env["TEST_PARTIAL"])
sys.exit(125)
