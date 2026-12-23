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


if __name__ == "__main__":
    print(prefix(sys.argv[1]))
