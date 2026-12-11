"""Model the transport independently of the host's private record parser."""

import base64
import json
import os
from pathlib import Path
import subprocess
import sys


def simulate(kind, args):
    match kind:
        case "proof":
            root = Path(os.environ["CONVERGENCE_FORWARD_ROOT"])
            result = subprocess.run(
                [
                    sys.executable,
                    "-I",
                    "-B",
                    root / "tests/fixtures/forwarding/probe.py",
                    Path(sys.argv[1]).parent.parent / "forwarding",
                    args[0],
                ],
                capture_output=True,
                check=False,
            )
            return result.returncode, result.stdout
        case "session":
            return 0, (os.environ.get("CONVERGENCE_SESSION_RESULT", "ok") + "\n").encode()
        case "downloader":
            return int(os.environ.get("CONVERGENCE_MANAGED_SETTINGS_FAILURE") == "true"), b""
        case "denial":
            if os.environ.get("CONVERGENCE_DENIAL_TRANSPORT_FAILURE") == "true":
                return 6, b""
            if failures := os.environ.get("CONVERGENCE_CONNECT_FAILURES"):
                path = Path(os.environ["CONVERGENCE_LOG"])
                with path.open("a") as stream:
                    print("proxy-connect", file=stream)
                if path.read_text().splitlines().count("proxy-connect") <= int(failures):
                    return 28, b""
            return 0, os.environ.get("CONVERGENCE_DENIAL_CODE", "403").encode()
        case "upstream":
            return 6 if os.environ.get("CONVERGENCE_UPSTREAM_FAILURE") == "true" else 0, b""
        case "lookup" | "login-lookup":
            return 0, b""
        case _:
            raise ValueError(kind)


def main():
    if os.environ.get("CONVERGENCE_SSH_FAILURE") == "true":
        return 255
    for check in json.load(sys.stdin):
        kind = check["Kind"]
        args = [os.fsdecode(base64.b64decode(value)) for value in check["Args"] or []]
        if log := os.environ.get("CONVERGENCE_SSH_LOG"):
            with Path(log).open("a") as stream:
                print("readiness", kind, *args, file=stream)
        status, output = simulate(kind, args)
        record = {"Kind": kind, "Exit": status}
        if output:
            record["Output"] = base64.b64encode(output).decode()
        print(json.dumps(record, separators=(",", ":")))
        if (
            status
            or (kind == "session" and output != b"ok\n")
            or (kind == "denial" and output != b"403")
        ):
            break
    return 0


if __name__ == "__main__":
    sys.exit(main())
