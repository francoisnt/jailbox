"""Expected resource names for test projects, independent of the runtime."""

import hashlib
import os
import re
import sys


def prefix(path):
    raw = os.fsencode(path)
    digest = hashlib.sha256(raw).hexdigest()[:12]
    name = os.path.basename(raw)[:24].lower()
    slug = re.sub(rb"[^a-z0-9]+", b"-", name).strip(b"-").decode("ascii")
    return f"jailbox-{slug}-{digest}" if slug else f"jailbox-{digest}"


def subnet_offset(name):
    return int(name[-12:-4], 16) % 16383 % 200


def seed_identity(state, result):
    """Give synthetic retained resources the stamp of the fixture directory."""
    status, token = result.stdout.split()
    if status != b"ok":
        raise AssertionError(result)
    state.mkdir(parents=True, exist_ok=True)
    state.chmod(0o700)
    record = state / "project-identity"
    record.write_bytes(b"ready " + token + b"\n")
    record.chmod(0o600)


if __name__ == "__main__":
    print(prefix(sys.argv[1]))
