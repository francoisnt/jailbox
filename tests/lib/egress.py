"""Require evidence of network enforcement over a working SSH session."""

from ipaddress import ip_address
import subprocess
import sys


def verify_listener(container, proxy):
    sockets = subprocess.run(
        ["podman", "exec", container, "netstat", "-lnt"],
        capture_output=True,
        text=True,
        check=True,
        timeout=15,
    ).stdout
    address = proxy.removeprefix("http://")
    port = ":" + address.rsplit(":", 1)[1]
    listeners = [
        fields[3]
        for line in sockets.splitlines()
        if (fields := line.split()) and fields[-1] == "LISTEN" and fields[3].endswith(port)
    ]
    if listeners != [address]:
        raise RuntimeError(f"expected only {address} listening on proxy port, got {sockets}")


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
    # The HTTP origin returns the caller's address. A proxy error cannot pass.
    ip_address(probe("curl -q -fsS --max-time 10 http://api.ipify.org/").stdout.strip())
    for target in ("not-in-allowlist.example.org", "www.example.com", "api.ipify.org:8111"):
        denied = probe(f"curl -q -sS --max-time 10 -D - -o /dev/null http://{target}/")
        if not denied.stdout.startswith(("HTTP/1.0 403 Filtered\n", "HTTP/1.1 403 Filtered\n")):
            raise RuntimeError(f"expected HTTP proxy denial for {target}, got {denied.stdout!r}")
    for target in ("api.ipify.org:8080", "www.example.com", "not-in-allowlist.example.org"):
        tunnel = probe(curl + f"'%{{http_connect}}' https://{target}/", 56)
        if tunnel.stdout != "403":
            raise RuntimeError(f"expected CONNECT denial for {target}, got {tunnel.stdout!r}")


if __name__ == "__main__":
    verify(*sys.argv[1:])
