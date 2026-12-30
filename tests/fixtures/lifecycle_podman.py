"""Model exact-name Podman resources and concurrent deletion."""

import json
import os
from pathlib import Path
import sys

env = os.environ
state = Path(env["FAKE_PODMAN_STATE"])


def fault(key, value):
    if env.get("FAKE_PODMAN_" + key) == value:
        sys.exit(125)


def record(kind, action, name):
    with (state / "actions").open("a") as log:
        print(kind, action, name, file=log)


def main(kind, *args):
    if kind == "version" and args == ("--format", "{{.Server.Version}}"):
        print("5.0.0")
        return 0
    if kind == "unshare":
        return 0
    if kind in ("stop", "rm"):
        action, kind = kind, "container"
    else:
        action, *args = args
    if action in ("ls", "exists"):
        fault("EXISTS_ERROR_KIND", kind)
        if action == "ls":
            print(json.dumps([{"name": p.name.split(".", 1)[1]} for p in state.glob(kind + ".*")]))
            return 0
        if (state / "vanished").exists():
            fault("RECHECK_ERROR", "1")
        return int(not (state / f"{kind}.{args[0]}").is_file())
    if action == "inspect":
        fault("INSPECT_ERROR_KIND", kind)
        rows = []
        for name in args:
            path = state / f"{kind}.{name}"
            if path.is_file():
                labels = dict(
                    line.split("=", 1) for line in path.read_text().splitlines() if "=" in line
                )
                data = {"Labels": labels}
                rows.append({"Name": name, **({"Config": data} if kind == "container" else data)})
        print(json.dumps(rows))
        return 0 if len(rows) == len(args) else 125
    name = args[-1]
    path = state / f"{kind}.{name}"
    if kind == "volume" and action == "create":
        if args[::2][:-1] != ["--label", "--label", "--opt"] or args[5] != "o=uid=0,gid=0":
            return 1
        path.write_text(f"{args[1]}\n{args[3]}\n")
    elif action == "rm":
        if name == env.get("FAKE_PODMAN_VANISH_NAME"):
            path.unlink(missing_ok=True)
            (state / "vanished").touch()
            return 125
        fault("REMOVE_ERROR_NAME", name)
        if (
            kind == "image"
            and name.endswith("-dev")
            and (state / f"image.{name[:-4]}-image").exists()
        ):
            return 125
        path.unlink()
    elif action != "stop" or not path.is_file():
        return 1
    record(kind, action, name)
    return 0


sys.exit(main(*sys.argv[1:]))
