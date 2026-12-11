"""Read the label-only engine fixture in the same shape as Podman inspect."""

import json
import os
from pathlib import Path
import sys

kind, *names = sys.argv[1:]
state = Path(os.environ["FAKE_PODMAN_STATE"])
rows = []
status = 0
for name in names:
    path = state / f"{kind}.{name}"
    if not path.is_file():
        status = 125
        continue
    labels = dict(line.split("=", 1) for line in path.read_text().splitlines() if "=" in line)
    data = {"Name": name}
    if kind == "container":
        data["Config"] = {"Labels": labels}
    else:
        data["Labels"] = labels
    rows.append(data)
print(json.dumps(rows))
sys.exit(status)
