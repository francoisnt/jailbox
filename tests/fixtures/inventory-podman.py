"""Only allow the inventory probes expected by the public status command."""

import os
import sys

env = os.environ
prefix = env["TEST_PREFIX"]
args = sys.argv[1:]
with open(env["TEST_CALLS"], "a") as log:
    print(*args, file=log)
kind, operation, name = args
if operation == "exists" and (kind, name) in {
    ("container", prefix),
    ("container", prefix + "-proxy"),
    ("network", prefix + "-net"),
    ("network", prefix + "-net-internal"),
    ("network", prefix + "-net-external"),
    ("volume", prefix + "-home"),
}:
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
