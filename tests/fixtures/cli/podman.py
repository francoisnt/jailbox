"""Small on-disk engine for public command tests. Save the actual launch arguments."""

import os
import sys

env = os.environ
root = env["CONVERGENCE_ENGINE"]
os.chdir(root)
args = sys.argv[1:]
kind = args[0]
action = args[1] if len(args) > 1 else ""
name = args[2] if len(args) > 2 else ""
resource = f"{kind}.{name}"


def setting(key):
    return env.get("CONVERGENCE_" + key, "")


def log(*values):
    with open(setting("LOG"), "a") as stream:
        print(*values, file=stream)


def save(path, value):
    with open(path, "w") as stream:
        print(value, file=stream)


def read(path):
    with open(path) as stream:
        return stream.read().strip()


def remove(path):
    try:
        os.unlink(path)
    except FileNotFoundError:
        pass


def option(key, default=""):
    return args[args.index(key) + 1] if key in args else default


def image(tag):
    return "image." + tag.removeprefix("localhost/").removesuffix(":latest")


def tracked(tag):
    return setting("TRACK_IMAGE_TAGS") == "true" and image(tag).endswith(
        ("-dev", "-image", "-proxy")
    )


def image_id(tag):
    return setting("PROXY_IMAGE" if tag.endswith("-proxy") else "IMAGE")


def create():
    log(*args)
    if setting("FAIL_MUTATION") == kind + ":before":
        return 42
    labels = dict(args[i + 1].split("=", 1) for i, v in enumerate(args) if v == "--label")
    save(
        kind + "." + args[-1],
        labels.get("jailbox.ephemeral-home", labels.get("jailbox.config-digest", "")),
    )
    if kind == "volume":
        save("home-generation." + args[-1], labels.get("jailbox.home-generation", ""))
    os.makedirs("home", exist_ok=True)
    return 42 if setting("FAIL_MUTATION") == kind + ":after" else 0


def run():
    if "--rm" in args:
        log("probe")
        if setting("FAIL_PROBE") == "true":
            return 125
        if option("--entrypoint") not in ("/bin/sh", "bash"):
            return 24
        if "for pm in" in args[-1]:
            print("apt-get")
        if "id -u jailbox; id -g jailbox" in args[-1]:
            print("1000\n1000")
        return 0
    log("run", *args)
    receipt = option("--cidfile")
    if receipt and setting("COLLIDE_PORT") == "true":
        print("Error: address already in use", file=sys.stderr)
        return 125
    if setting("REJECT_MASK") == "true" and any(x.startswith("mask=") for x in args):
        return 125
    container = option("--name")
    path = "container." + container
    with open(path + ".argv", "wb") as stream:
        stream.write(b"\0".join(map(os.fsencode, args)) + b"\0")
    save(path, option("--label").split("=", 1)[1])
    save(path + ".status", "running")
    save(path + ".id", "4".zfill(64))
    save(path + ".image", image_id(container))
    if receipt:
        save(receipt, read(path + ".id"))
        os.chmod(receipt, 0o600)
    return int(setting("FAIL_CREATE") == container)


def main():
    if trace := setting("PODMAN_CALLS"):
        with open(trace, "a") as stream:
            print(*args, file=stream)
    if args == ["version", "--format", "{{.Server.Version}}"]:
        print(env.get("CONVERGENCE_VERSION", "4.9.3"))
        if status := int(setting("VERSION_STATUS") or 0):
            print("Cannot connect to Podman. Try podman machine start.", file=sys.stderr)
        return status
    if (kind, action) in {("network", "create"), ("image", "exists")} and setting("REPLACE_SETUP"):
        with open(setting("REPLACE_SETUP"), "a") as stream:
            print("# replaced during launch", file=stream)
    match kind, action:
        case "info", "--format":
            assert args[2] == "{{.Host.Arch}}"
            print("amd64")
        case (("network" | "volume"), "ls"):
            import json

            print(
                json.dumps(
                    [{"name": f.split(".", 1)[1]} for f in os.listdir() if f.startswith(kind + ".")]
                )
            )
        case "image", "exists":
            if tracked(name):
                return int(not os.path.isfile(image(name)))
            return int(setting("IMAGE_MISSING") == "true")
        case (("network" | "container" | "volume"), "exists"):
            return int(not os.path.isfile(resource))
        case (("network" | "container" | "volume"), "inspect"):
            if "--format" not in args:
                sys.path.insert(0, setting("TOOLS"))
                import reports

                return reports.main()
            if not os.path.isfile(resource) or setting("INSPECT_ERROR") == kind:
                return 125
            match option("--format"):
                case "{{.State.Status}}":
                    print(read(resource + ".status"))
                case "{{.Id}}":
                    print(read(resource + ".id"))
                case "{{.Mountpoint}}":
                    print(root + "/home")
                case "{{json .Mounts}}":
                    print('[{"Type":"volume","RW":true,"Source":"%s/home"}]' % root)
                case _:
                    raise ValueError(args)
        case "image", "inspect":
            value = read(image(name)) if tracked(name) else image_id(name)
            print('[{"Id":"%s","Architecture":"amd64"}]' % value)
        case "image", "tag":
            log(*args)
            if setting("FAIL_RESTORE_TAG") == args[3]:
                return 125
            save(image(args[3]), name)
        case "image", "untag":
            log(*args)
            if read(image(args[3])) != name:
                return 125
            os.unlink(image(args[3]))
        case (("volume" | "network"), "create"):
            return create()
        case (("network" | "volume" | "image"), "rm"):
            log(*args)
            remove(resource)
            if kind == "volume":
                remove("home-generation." + name)
            if kind == "network":
                remove(resource + ".recreated")
        case "ps", _:
            import json

            network = setting("FOREIGN_NETWORK")
            print(
                json.dumps(
                    [{"Names": ["foreign-container"], "Networks": [network]}]
                    if network and "network=" + network in args
                    else []
                )
            )
        case "build", _:
            log("build", *args)
            if tracked(option("-t")):
                save(image(option("-t")), image_id(option("-t")))
        case "pull", _:
            log("pull", action)
        case "unshare", _:
            pass
        case "run", _:
            return run()
        case (("start" | "stop"), _):
            log(kind, action)
            if kind == "start" and setting("FAIL_START") == action:
                return 125
            save("container." + action + ".status", "running" if kind == "start" else "exited")
        case "rm", _:
            container = args[-1]
            log("rm", container)
            if (fifo := setting("ROLLBACK_FIFO")) and action == "-f":
                import signal

                signal.alarm(15)
                save(fifo + ".ready", "ready")
                with open(fifo) as stream:
                    if stream.readline() != "release\n":
                        return 125
            if setting("FAIL_REMOVE") == container:
                return 125
            path = "container." + container
            for f in os.listdir():
                if f == path or f.startswith(path + "."):
                    remove(f)
        case "exec", "--env":
            if "git-config" in args:
                log("git-config")
                status = setting("GIT_CONFIG_STATUS")
                if status == "3":
                    print("Error: a sandbox Git remote already uses jailbox-check", file=sys.stderr)
                return int(status or 0)
            if "downloader" in args:
                log("sync")
                return 0
            if "reconcile-permissions" in args:
                return 0
            raise ValueError(args)
        case "exec", _:
            if setting("PROXY_FAILURE") == "true":
                return 125
            print("route-ok\ndenied" if "proxy-ready" in args else "HTTP/1.0 403 Forbidden\r\n\r")
        case _:
            raise ValueError(args)
    return 0


sys.exit(main())
