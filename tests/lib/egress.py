"""Require evidence of network enforcement over a working SSH session."""

import subprocess
import sys


def verify(config, host):
    def probe(command, status=0):
        result = subprocess.run(
            ["ssh", "-T", "-F", config, "-o", "ConnectTimeout=3", host, command],
            capture_output=True,
            text=True,
            timeout=30,
        )
        if result.returncode != status:
            raise RuntimeError(
                f"{command}: expected {status}, got {result.returncode}: {result.stderr}"
            )
        return result

    # The egress stage runs Debian. getent returns 2 for an unknown key.
    probe("getent hosts localhost")
    probe("getent hosts api.ipify.org", 2)
    probe("curl -fsS --connect-timeout 5 --max-time 10 https://api.ipify.org >/dev/null")
    probe(
        "if command -v wget >/dev/null 2>&1; then wget -qO- --timeout=10 https://api.ipify.org >/dev/null; fi"
    )
    probe("curl -q --noproxy '*' --connect-timeout 5 --max-time 5 -fsS https://example.com", 6)
    direct = probe("LC_ALL=C timeout 5 bash -c 'exec 3<>/dev/tcp/8.8.8.8/443'", 1)
    if "Network is unreachable" not in direct.stderr:
        raise RuntimeError(f"no evidence of missing external route: {direct.stderr}")
    curl = "curl -q --connect-timeout 5 --max-time 10 -sS -o /dev/null -w "
    denied = probe(curl + "'%{http_code}' http://not-in-allowlist.example.org")
    if denied.stdout != "403":
        raise RuntimeError(f"expected HTTP proxy denial, got {denied.stdout!r}")
    tunnel = probe(curl + "'%{http_connect}' https://api.ipify.org:8080/", 56)
    if tunnel.stdout != "403":
        raise RuntimeError(f"expected CONNECT denial, got {tunnel.stdout!r}")


if __name__ == "__main__":
    verify(*sys.argv[1:])
