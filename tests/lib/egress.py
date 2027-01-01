"""Require evidence of network enforcement over a working SSH session."""

from ipaddress import ip_address
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

import resource_ledger as ledger
from stages import cleanup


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
    probe("wget -qO- --tries=1 --timeout=10 https://api.ipify.org >/dev/null")
    probe("curl -q --noproxy '*' --connect-timeout 5 --max-time 5 -fsS https://example.com", 6)
    direct = probe("LC_ALL=C timeout 5 bash -c 'exec 3<>/dev/tcp/8.8.8.8/443'", 1)
    if "Network is unreachable" not in direct.stderr:
        raise RuntimeError(f"no evidence of missing external route: {direct.stderr}")
    # The HTTP origin returns the caller's address. A proxy error cannot pass.
    ip_address(probe("curl -q -fsS --max-time 10 http://api.ipify.org/").stdout.strip())


def verify_filter(stage, proxy, image, state):
    """Run the launch image and policy with only the fixture on loopback."""
    server, client = proxy + "-local", proxy + "-origins"
    ledger.record(stage.ledger, [("container", client), ("container", server)])
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory) / "fixture"
        root.mkdir()
        config = (state / "tinyproxy.conf").read_text().splitlines()
        port = next(line.split()[1] for line in config if line.startswith("Port "))
        control = str(int(port) + 1)
        local = [line for line in config if not line.startswith(("Listen ", "Allow "))]
        local.extend(["Listen 127.0.0.1", "Allow 127.0.0.1"])
        (root / "tinyproxy.conf").write_text("\n".join(local) + "\n")
        (root / "control.conf").write_text(f"Port {control}\nListen 127.0.0.1\nAllow 127.0.0.1\n")
        (root / "resolv.conf").write_text("nameserver 127.0.0.1\n")
        shutil.copyfile(state / "tinyproxy-filter", root / "filter")
        for name in ("proxy_fixture.py", "proxy_cases.py"):
            shutil.copyfile(Path(__file__).with_name(name), root / name)
        for path in root.iterdir():
            path.chmod(0o644)
        root.chmod(0o755)
        run = [
            "podman",
            "run",
            "--pull=never",
            "--read-only",
            "--http-proxy=false",
            "--cap-drop=ALL",
            "--security-opt=no-new-privileges",
        ]
        # Bind DNS, HTTP and HTTPS in this private network without capabilities.
        client_id = Path(directory) / "client.id"
        stage.run(
            *run,
            "-d",
            "--name",
            server,
            "--network=none",
            "--sysctl=net.ipv4.ip_unprivileged_port_start=0",
            "--user=tinyproxy",
            "-v",
            f"{root}:/etc/tinyproxy:ro,z",
            "-v",
            f"{root}/resolv.conf:/etc/resolv.conf:ro,z",
            proxy,
        )
        try:
            stage.run(
                "podman",
                "exec",
                "-d",
                server,
                "tinyproxy",
                "-d",
                "-c",
                "/etc/tinyproxy/control.conf",
            )
            print(
                stage.run(
                    *run,
                    "--cidfile",
                    client_id,
                    "--name",
                    client,
                    "--network=container:" + server,
                    "-v",
                    f"{root}:/fixture:ro,z",
                    image,
                    "python3",
                    "-B",
                    "/fixture/proxy_fixture.py",
                    port,
                    control,
                    timeout=90,
                )
            )
        finally:
            try:
                with cleanup():
                    if client_id.exists():
                        stage.run("podman", "rm", "-f", "--cidfile", client_id)
            finally:
                with cleanup():
                    stage.run("podman", "rm", "-f", server)


if __name__ == "__main__":
    verify(*sys.argv[1:])
