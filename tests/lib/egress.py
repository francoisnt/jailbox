"""Require evidence of network enforcement over a working SSH session."""

from ipaddress import ip_address
from pathlib import Path
from select import select
import shlex
import shutil
import subprocess
import sys
import tempfile
import time

import resource_ledger as ledger
from stages import cleanup

PROXY_MEMORY = 128 << 20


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


def verify(config, host, *, stopped=False):
    def probe(command, statuses=(0,)):
        result = subprocess.run(
            ["ssh", "-T", "-F", config, "-o", "ConnectTimeout=3", host, command],
            capture_output=True,
            text=True,
            timeout=30,
        )
        if result.returncode not in statuses:
            raise RuntimeError(
                f"{command}: expected {statuses}, got {result.returncode}: {result.stderr}"
            )
        return result

    # The egress stage runs Debian. getent returns 2 for an unknown key.
    probe("getent hosts localhost")
    probe("getent hosts api.ipify.org", (2,))
    if not stopped:
        probe("curl -fsS --connect-timeout 5 --max-time 10 https://api.ipify.org >/dev/null")
        probe("wget -qO- --tries=1 --timeout=10 https://api.ipify.org >/dev/null")
    probe("curl -q --noproxy '*' --connect-timeout 5 --max-time 5 -fsS https://example.com", (6,))
    direct = probe("LC_ALL=C timeout 5 bash -c 'exec 3<>/dev/tcp/8.8.8.8/443'", (1,))
    if "Network is unreachable" not in direct.stderr:
        raise RuntimeError(f"no evidence of missing external route: {direct.stderr}")
    if stopped:
        # curl reports connection failure or timeout while the proxy address is down.
        result = probe("curl -q -fsS --max-time 5 https://api.ipify.org", (7, 28))
        assert not result.stdout
        return
    # The HTTP origin returns the caller's address. A proxy error cannot pass.
    ip_address(probe("curl -q -fsS --max-time 10 http://api.ipify.org/").stdout.strip())


def exhaust_memory(case, container):
    # Writes to tmpfs count against the cgroup, but not the writer's resident
    # memory. Keep dd small even when it inherits a high OOM score from CI.
    command = ["podman", "exec", container]
    mounts = ("/tmp", "/dev/shm")
    usage = case.run(*command, "df", "-Pk", *mounts)
    free = {row[-1]: int(row[3]) for line in usage.splitlines()[1:] if (row := line.split())}
    # Neither mount alone is guaranteed to hold the full limit.
    remaining = PROXY_MEMORY // 1024
    if sum(free[path] for path in mounts) < remaining:
        raise RuntimeError(f"insufficient tmpfs space for proxy memory test: {usage}")
    case.run(*command, "sh", "-c", "echo 1000 > /proc/1/oom_score_adj")
    for path in mounts:
        count = min(remaining, free[path])
        if not count:
            continue
        pressure = subprocess.run(
            [*command, "dd", "if=/dev/zero", f"of={path}/fill", "bs=1024", f"count={count}"],
            capture_output=True,
            timeout=20,
        )
        if pressure.returncode:
            break
        remaining -= count
    else:
        raise RuntimeError("proxy exceeded its memory limit")
    try:
        status = case.run("podman", "wait", container, timeout=15)
    except subprocess.TimeoutExpired as error:
        raise RuntimeError(f"proxy still running after tmpfs write: {pressure}") from error
    killed = case.run(
        "podman", "container", "inspect", container, "--format", "{{.State.OOMKilled}}"
    )
    if (status, killed) != ("137", "true"):
        raise RuntimeError(f"expected proxy OOM kill, got {status=}, {killed=}: {pressure}")


def verify_capacity(case, proxy, launch):
    container = case.ctr + "-proxy"
    command = ["podman", "exec", container]
    values = case.run(
        *command,
        "cat",
        *(
            "/sys/fs/cgroup/" + name
            for name in ("memory.max", "memory.swap.max", "pids.max", "cpu.max")
        ),
    )
    memory, swap, tasks, quota, period = map(int, values.split())
    if (memory, swap, tasks) != (PROXY_MEMORY, 0, 256) or not quota == 2 * period > 0:
        raise RuntimeError(f"unexpected proxy cgroup limits: {values}")

    script = Path(__file__).parents[1] / "fixtures/proxy_load.py"
    remote = shlex.join(["python3", "-c", script.read_text()])
    with subprocess.Popen(
        [*case.ssh, remote], stdin=subprocess.PIPE, stdout=subprocess.PIPE
    ) as load:
        try:
            if not select([load.stdout], [], [], 20)[0] or load.stdout.readline() != b"sent\n":
                raise RuntimeError("could not send all 64 requests")
            # An established connection alone can still be waiting in the TCP backlog.
            # Require the proxy to have read all 64 incomplete requests at once.
            deadline = time.monotonic() + 15
            while True:
                sockets = case.run(*command, "netstat", "-nt", timeout=10)
                active = sum(
                    1
                    for line in sockets.splitlines()
                    if (fields := line.split())
                    and fields[-1] == "ESTABLISHED"
                    and fields[3] == proxy.removeprefix("http://")
                    and fields[1] == "0"
                )
                if active == 64:
                    break
                if load.poll() is not None or time.monotonic() >= deadline:
                    raise RuntimeError(f"expected 64 active requests, got {active}: {sockets}")
                time.sleep(0.1)
            used = case.run(*command, "cat", "/sys/fs/cgroup/memory.current")
            print(f"Proxy with 64 active requests uses {int(used)} bytes including measurement")
            result = subprocess.run(
                [*launch, "exec", "true"],
                cwd=case.root,
                env=case.env,
                capture_output=True,
                timeout=30,
            )
            if result.returncode:
                assert (
                    b"proxy readiness probe failed" in result.stderr and b"retry" in result.stderr
                ), result
            load.communicate(b"finish\n", timeout=20)
            assert load.returncode == 0
        finally:
            if load.poll() is None:
                load.kill()
    case.run(*launch, "exec", "true", timeout=30)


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
