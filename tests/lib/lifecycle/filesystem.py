"""Run once inside podman unshare for all roots, without reading links or FIFOs."""

import os
from pathlib import Path
import stat
import hashlib
import json
import sys


def seed(home):
    # UID zero in the namespace is the host user mapped by keep-id.
    os.chown(home, 0, 0)
    home.chmod(0o755)
    marker = home / "lifecycle-marker"
    marker.write_text("retained\n")
    marker.chmod(0o644)
    info = home.stat()
    if (info.st_uid, info.st_gid, stat.S_IMODE(info.st_mode)) != (0, 0, 0o755):
        raise ValueError("unexpected home ownership or permissions")


def entries(path, contents_only):
    info = path.lstat()
    record = [str(path)]
    if not contents_only:
        record.extend(
            (info.st_mode, info.st_uid, info.st_gid, info.st_ino, info.st_size, info.st_mtime_ns)
        )
    if stat.S_ISREG(info.st_mode):
        digest = hashlib.sha256()
        with path.open("rb") as stream:
            for chunk in iter(lambda: stream.read(65536), b""):
                digest.update(chunk)
        record.append(digest.hexdigest())
    elif contents_only and not stat.S_ISDIR(info.st_mode):
        return
    elif stat.S_ISLNK(info.st_mode):
        record.append(os.readlink(path))
    if not contents_only or stat.S_ISREG(info.st_mode):
        yield record
    if stat.S_ISDIR(info.st_mode):
        for child in sorted(path.iterdir()):
            yield from entries(child, contents_only)


def snapshot(roots, *, contents_only=False):
    result = bytearray()
    for root in roots:
        try:
            mode = root.lstat().st_mode
        except FileNotFoundError:
            if contents_only:
                raise
            continue
        if not stat.S_ISDIR(mode):
            raise NotADirectoryError(root)
        for record in entries(root, contents_only):
            result.extend(json.dumps(record).encode() + b"\n")
    return bytes(result)


if __name__ == "__main__":
    if sys.argv[1] == "seed":
        seed(Path(sys.argv[2]))
    else:
        sys.stdout.buffer.write(snapshot(map(Path, sys.argv[2:])))
