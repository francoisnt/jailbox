"""Change one setting in the real development container arguments."""

REMOTE = "/home/jailbox/project"


def damaged(args, variant, project, socket_source):
    args = list(args)
    if variant == "socket-mount":
        socket_source.write_text("fixture")
        socket_source.chmod(0o644)
        return ["-v", f"{socket_source}:/run/podman/podman.sock:ro,Z", *args]
    if variant == "undeclared-overlay":
        extra = project / "extra"
        extra.mkdir(exist_ok=True)
        extra.chmod(0o755)
        return ["-v", f"{extra}:{REMOTE}/extra:Z,rw,rprivate", *args]
    if variant in ("wrong-project", "readonly-clone"):
        (old,) = [arg for arg in args if arg.endswith(f":{REMOTE}:Z,rprivate")]
        if variant == "wrong-project":
            other = project.parent / "other"
            other.mkdir(exist_ok=True)
            new = f"{other}:{REMOTE}:Z,rprivate"
        else:
            new = old.replace(":Z,rprivate", ":Z,ro,rprivate")
    else:
        old, new = {
            "rootfs": ("--read-only", "--read-only=false"),
            "capabilities": ("--cap-drop=ALL", "--cap-drop=CHOWN"),
            "privileges": ("--security-opt=no-new-privileges", None),
        }[variant]
    if args.count(old) != 1 or old == new:
        raise ValueError(f"{variant} needs one matching production option")
    index = args.index(old)
    args[index : index + 1] = [] if new is None else [new]
    return args
