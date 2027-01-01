"""Emit Podman's inspection JSON from the convergence fixture's recorded argv."""

import json
import os
import sys

ROOT = os.environ["CONVERGENCE_ENGINE"]
CONTAINER_TIME = "2026-01-02T03:04:05.123456789Z"
NETWORK_TIME = "2026-01-01T03:04:05.123456789+00:00"
DEFECT = os.environ.get("CONVERGENCE_BAD_PROPERTY", "")


def read(path):
    with open(path) as stream:
        return stream.read().removesuffix("\n")


def labels(arguments):
    return dict(
        arguments[i + 1].split("=", 1) for i, arg in enumerate(arguments) if arg == "--label"
    )


def container(name, path):
    with open(path + ".argv", "rb") as stream:
        args = os.fsdecode(stream.read()).split("\0")[:-1]
    # Names contain no dots, and each fake resource stores its argv alongside it.
    status = read(path + ".status")
    running = status == "running"
    proxy = name.endswith("-proxy")
    mount_records = []
    networks = {}
    env = []
    for i, arg in enumerate(args):
        if arg == "-v":
            source, destination, *options = args[i + 1].split(":")
            options = options[0].split(",") if options else []
            mount_records.append(
                {
                    "Type": "bind" if source.startswith("/") else "volume",
                    "Source": source if source.startswith("/") else ROOT + "/home",
                    "Name": "" if source.startswith("/") else source,
                    "Destination": destination,
                    "RW": "ro" not in options,
                    "Propagation": "rprivate" if "rprivate" in options else "",
                }
            )
        elif arg == "--network":
            network, _, option = args[i + 1].partition(":")
            networks[network] = {"NetworkID": network} if running else {}
            if option.startswith("ip="):
                networks[network]["IPAddress"] = option[3:]
            if network.endswith("-external"):
                networks[network]["Gateway"] = "10.89.0.1"
        elif arg == "--env":
            env.append(args[i + 1])
    limits = {}
    if proxy and DEFECT != "proxy-limits":
        options = dict(arg.split("=", 1) for arg in args if arg.startswith("--") and "=" in arg)
        limits = {
            "Memory": int(options.get("--memory", 0)),
            "MemorySwap": int(options.get("--memory-swap", 0)),
            "CpuPeriod": 100000,
            "CpuQuota": int(options.get("--cpus", 0)) * 100000,
            "PidsLimit": int(options.get("--pids-limit", 0)),
        }
    port_bindings = {}
    if "-p" in args:
        port = args[args.index("-p") + 1].split(":")[1]
        port_bindings["2222/tcp"] = [{"HostIp": "127.0.0.1", "HostPort": port}]
    if not proxy:
        if DEFECT == "Mounts":
            mount_records = []
        elif DEFECT == "legacy-identity":
            generation = os.environ["CONVERGENCE_GENERATION"]
            mount_records.append(
                {
                    "Type": "bind",
                    "Destination": "/home/jailbox/.gitconfig",
                    "Source": os.path.dirname(generation) + "/gitconfig",
                    "RW": False,
                }
            )
        elif DEFECT.startswith('.Destination "'):
            mount_records = [
                mount
                for mount in mount_records
                if mount["Destination"] != DEFECT.removeprefix('.Destination "').removesuffix('"')
            ]
        elif DEFECT == "host-project":
            for mount in mount_records:
                if mount["Destination"] == "/home/jailbox/project":
                    mount["Source"] = os.environ["CONVERGENCE_PROJECT"]
        elif DEFECT == "extra-mount":
            mount_records.append(
                {"Type": "bind", "Destination": "/extra", "Source": "/tmp", "RW": True}
            )
        elif DEFECT == "NetworkSettings":
            networks = {}
        elif DEFECT == "PortBindings":
            port_bindings = {}
        elif DEFECT == "DifferentPort":
            port_bindings["2222/tcp"][0]["HostPort"] = "50223"
        elif DEFECT == ".Config.Env":
            env = []
    ids = {"UidMap": ["1000:0:1"], "GidMap": ["1000:0:1"]}
    if not proxy and DEFECT == "UsernsMode":
        ids["GidMap"] = ["0:0:65536"]
    current_labels = labels(args)
    current_labels["jailbox.config-digest"] = read(path)
    return {
        "Name": name,
        "Id": read(path + ".id"),
        "Created": CONTAINER_TIME,
        "Pod": "",
        "State": {"Status": status, "Running": running},
        "EffectiveCaps": ["CAP_NET_ADMIN"] if DEFECT == "EffectiveCaps" else [],
        "BoundingCaps": [],
        "Mounts": mount_records,
        "NetworkSettings": {"Networks": networks},
        "Config": {
            "User": "tinyproxy" if proxy else "1000:1000",
            "Env": env,
            "Labels": current_labels,
        },
        "HostConfig": {
            **limits,
            "ReadonlyRootfs": DEFECT != "ReadonlyRootfs",
            "Privileged": DEFECT == "Privileged",
            "CapAdd": None,
            "Devices": [],
            "SecurityOpt": [] if DEFECT == "SecurityOpt" else ["no-new-privileges"],
            "PidMode": "",
            "IpcMode": "private",
            "UTSMode": "",
            "NetworkMode": "bridge",
            "Tmpfs": {"/run": "", "/tmp": ""},
            "UsernsMode": "private",
            "IDMappings": ids,
            "PortBindings": port_bindings,
        },
    }


def volume(name, path):
    metadata = {"jailbox.ephemeral-home": read(path)}
    generation = ROOT + f"/home-generation.{name}"
    if os.path.exists(generation):
        metadata["jailbox.home-generation"] = read(generation)
    if inspections := os.environ.get("CONVERGENCE_VOLUME_INSPECTIONS"):
        with open(inspections, "a") as stream:
            print(name, file=stream)
    return {"Name": name, "Labels": metadata, "Mountpoint": ROOT + "/home"}


def network(name, path):
    internal = name.endswith("-internal")
    return {
        "name": name,
        "id": "3" * 64,
        "created": (
            "2026-01-03T03:04:05Z" if os.path.exists(path + ".recreated") else NETWORK_TIME
        ),
        "driver": "bridge",
        "internal": internal,
        "dns_enabled": not internal,
        "ipv6_enabled": False,
        "subnets": [{"subnet": "10.240.57.0/24"}],
        "labels": {"jailbox.config-digest": read(path)},
    }


def main():
    kind, _, *names = sys.argv[1:]
    result = []
    failed = False
    for name in names:
        path = ROOT + f"/{kind}.{name}"
        if not os.path.isfile(path) or os.environ.get("CONVERGENCE_INSPECT_ERROR") == kind:
            failed = True
            continue
        result.append(
            {"container": container, "network": network, "volume": volume}[kind](name, path)
        )
    print(json.dumps(result))
    return 125 if failed else 0
