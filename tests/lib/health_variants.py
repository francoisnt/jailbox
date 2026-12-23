"""Change one setting in the real development container arguments."""

from pathlib import Path
import sys

REMOTE = "/home/jailbox/project"


def damaged(args, variant, project, socket_source, protected="attachment-policy"):
    args = list(args)
    if variant in ("socket-mount", "mask-socket"):
        socket_source.write_text("fixture")
        socket_source.chmod(0o644)
        target = (
            "/run/podman/podman.sock:ro,Z"
            if variant == "socket-mount"
            else f"{REMOTE}/writable-file:ro,Z,rprivate"
        )
        return ["-v", f"{socket_source}:{target}", *args]
    if variant in ("undeclared-overlay", "mask-overlay"):
        path = "writable-lane/hidden/data"
        if variant == "undeclared-overlay":
            path = "writable-lane/protected/extra"
            (project / path).mkdir(parents=True, exist_ok=True)
            (project / path).chmod(0o755)
        return ["-v", f"{project}/{path}:{REMOTE}/{path}:Z,rw,rprivate", *args]

    if variant == "missing-mask":
        (old,) = [arg for arg in args if arg.startswith("mask=")]
        new = "mask=/proc/kcore"
    elif variant in ("protected-mount", "writable-mount"):
        path, before, after = (
            (protected, "ro", "rw")
            if variant == "protected-mount"
            else ("writable-lane", "rw", "ro")
        )
        base = f"{project}/{path}:{REMOTE}/{path}:Z,"
        old, new = base + before + ",rprivate", base + after + ",rprivate"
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


if __name__ == "__main__":
    variant, project, socket_source, *args = sys.argv[1:]
    # The matrix fixture uses newline-free arguments.
    print(*damaged(args, variant, Path(project), Path(socket_source)), sep="\n")
