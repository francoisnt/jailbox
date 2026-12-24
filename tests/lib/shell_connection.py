"""Read the proxy from a successful, fully framed public connection response."""

import os
from pathlib import Path
import re
import subprocess
import sys


def proxy(data):
    required = [b"ssh_config", b"ssh_host", b"remote_path", b"project_id", b"proxy_url"]
    fields = {}
    if not data.endswith(b"\0"):
        raise ValueError("unterminated connection record")
    for record in data[:-1].split(b"\0"):
        name, separator, value = record.partition(b"\t")
        if not separator or not re.fullmatch(rb"[a-z][a-z0-9_]*", name) or name in fields:
            raise ValueError(f"invalid or duplicate connection field {name!r}")
        fields[name] = value
    if list(fields)[: len(required)] != required:
        raise ValueError("missing or reordered connection field")
    url = fields[b"proxy_url"]
    if url and not re.fullmatch(rb"http://(?:[0-9]{1,3}\.){3}[0-9]{1,3}:8888", url):
        raise ValueError("invalid connection proxy URL")
    return url.decode("ascii")


def read_proxy(project, cli, output, env=None):
    with output.open("wb") as stream:
        subprocess.run([cli, "connection-info"], cwd=project, env=env, stdout=stream, check=True)
    return proxy(output.read_bytes())


if __name__ == "__main__":
    print(read_proxy(Path(sys.argv[1]), sys.argv[2], Path(sys.argv[3]), os.environ), end="")
