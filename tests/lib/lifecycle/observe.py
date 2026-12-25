"""Observe the public CLI against independent engine and fixture evidence."""

import os
import signal
import subprocess
import sys
import time
from runner_log import ROOT
from .processes import append, require

LIB = ROOT / "tests/lib"
HEALTH = "rootfs capabilities privileges protected-mount socket-mount writable-mount undeclared-overlay missing-mask mask-overlay mask-socket ssh proxy upstream".split()
REMOTE = "/home/jailbox/project"


def snapshot_required(row, command, phase):
    if command == "up":
        if phase == "initial":
            return row in {
                "absent",
                "running",
                "stopped",
                "stopped-egress",
                "missing-proxy",
                "missing-network",
                "ssh-mode",
                "partial-ssh",
            }
        return phase == "recovered" and row == "missing-proxy"
    return bool(
        row
        and row.startswith("home-")
        and row.endswith("-false")
        and (phase, command) in {("stopped", "stop"), ("cleaned", "--clean")}
    )


def snapshot(f):
    roots = [f.fixture / "state", f.project]
    chunks = []
    # Check every fixture name under every kind to catch wrong-kind collisions.
    names = (f.dev, f.proxy, *f.networks, f.volume)
    for kind, listing, fmt in (
        (
            "container",
            ("--all", "--format", "{{.Names}}"),
            "{{.Id}} {{.State.Status}} {{json .Config}} {{json .HostConfig}} {{json .Mounts}} {{json .NetworkSettings.Networks}}",
        ),
        ("network", ("--format", "{{.Name}}"), None),
    ):
        listed = set(f.podman(kind, "ls", *listing).splitlines())
        for name in names:
            if name in listed:
                chunks.append(f"{kind}:{name}\n".encode())
                chunks.append(
                    f.run(
                        "podman", kind, "inspect", name, *(("--format", fmt) if fmt else ())
                    ).stdout
                )
    # A different worker can remove a volume while Podman is listing it.
    fmt = "{{.Name}} {{.CreatedAt}} {{json .Labels}} {{.Mountpoint}}"
    for name in names:
        if not f.exists("volume", name):
            continue
        chunks.append(f"volume:{name}\n".encode())
        chunks.append(f.run("podman", "volume", "inspect", name, "--format", fmt).stdout)
        if name == f.volume:
            roots.append(f.volume_path())
    chunks.append(f.filesystem(*roots))
    return b"".join(chunks)


def images(f):
    return "".join(
        name + " " + f.podman("image", "inspect", name, "--format", "{{.Id}}") + "\n"
        for name in f.images
        if f.exists("image", name)
    ).encode()


def compare(f, name, read, action):
    before = read()
    (f.case / (name + "-before")).write_bytes(before)
    result = action()
    after = read()
    (f.case / (name + "-after")).write_bytes(after)
    require(before == after, f"{name} changed unexpectedly")
    return result


def subnet(f):
    return f.podman("network", "inspect", f.internal, "--format", "{{(index .Subnets 0).Subnet}}")


def proxy_url(network):
    return "http://" + network.removesuffix(".0/24") + ".2:8888"


def connection(f):
    records = dict(
        ssh_config=f.generation / "ssh_config",
        ssh_host=f.dev,
        remote_path=REMOTE,
        project_id=f.hash,
        proxy_url=proxy_url(subnet(f)) if f.egress else "",
        git_relay=f.env["JAILBOX_CONFIG_GIT_RELAY"],
        ephemeral_home=f.env["JAILBOX_CONFIG_EPHEMERAL_HOME"],
    )
    return os.fsencode("".join(f"{k}\t{v}\0" for k, v in records.items()))


def probe(f, phase, name, expected):
    base = f.case / f"{phase}.{name}"
    binary = b"binary\0input\xff\n" if name == "exec" else None
    args = {"status": ["status"], "connection": ["connection-info"], "exec": ["exec", "--", "cat"]}[
        name
    ]
    if binary:
        base.with_suffix(".exec.input").write_bytes(binary)
    result = f.run(f.cli, *args, input=binary, check=False)
    (f.case / (base.name + ".stdout")).write_bytes(result.stdout)
    (f.case / (base.name + ".stderr")).write_bytes(result.stderr)
    require(
        b"read-only observer attempted mutation" not in result.stderr, f"{name} attempted mutation"
    )
    if expected == "refuse":
        require(
            result.returncode != 0 and not result.stdout and result.stderr,
            f"invalid refusal: {base}",
        )
        return
    require(result.returncode == 0, f"{name} failed: {base}.stderr")
    if name == "status":
        wanted = (expected + "\n").encode()
    else:
        require(expected == "allow", "invalid attachment expectation")
        wanted = binary or connection(f)
    if not binary:
        (f.case / (base.name + ".expected")).write_bytes(wanted)
    require(result.stdout == wanted, f"wrong output: {base}.stdout")


def shell(f, phase, attachment):
    # Let the PTY driver close its own separate terminal session.
    f.run(
        sys.executable,
        LIB / "shell-terminal.py",
        "--cwd",
        f.project,
        "--expect",
        attachment,
        "--output",
        f.case / f"{phase}.shell",
        "--",
        f.cli,
        "shell",
        stop=signal.SIGTERM,
    )


def transport(f):
    args = [b"", b" ", b'"quotes"', b"*", b"line\n", b"\xff", b"--config", b"--"]
    wanted = b"".join(a + b"\0" for a in args)
    (f.case / "exec-argv.expected").write_bytes(wanted)
    actual = f.run(f.cli, "exec", "--", "printf", r"%s\0", *args).stdout
    (f.case / "exec-argv.actual").write_bytes(actual)
    require(actual == wanted, "exec argv changed")
    require(f.run(f.cli, "exec", "pwd").stdout == REMOTE.encode() + b"\n", "wrong exec directory")
    for code in (1, 42, 126, 127, 130, 255):
        require(
            f.run(
                f.cli, "exec", "bash", "-c", 'exit "$1"', "bash", str(code), check=False
            ).returncode
            == code,
            "exec lost remote status",
        )
    with (
        (f.case / "exec-argv.expected").open("rb") as source,
        f.start([f.cli, "exec", "cat"], stdin=source, stdout=subprocess.PIPE) as first,
    ):
        second = f.run(f.cli, "exec", "printf", "%s", "independent").stdout
        output = first.communicate()[0]
        (f.case / "exec-first").write_bytes(output)
        (f.case / "exec-second").write_bytes(second)
        require(
            first.returncode == 0 and output == wanted and second == b"independent",
            "concurrent exec lost input or argv",
        )


def proxy_environment(f):
    f.run(
        f.cli,
        "exec",
        "bash",
        "-s",
        "--",
        proxy_url(subnet(f)),
        input=(LIB / "sandbox/check-proxy-environment.sh").read_bytes(),
    )


def observe(
    f, phase, status, attachment, workload="full", *, row=None, command=None, snapshots=False
):
    started = time.time()
    require(workload in ("full", "readiness"), "unknown observation workload")
    key = f.case.name
    compare_state = snapshots or snapshot_required(row, command, phase)

    def save(label):
        for suffix, read in (("", snapshot), ("images-", images)):
            file = f.case / f"{phase}.status.{suffix}{label}"
            file.write_bytes(read(f))
            if label == "after":
                require(
                    file.read_bytes() == (f.case / f"{phase}.status.{suffix}before").read_bytes(),
                    f"observation changed state: {file}",
                )

    if compare_state:
        save("before")
    probe(f, phase, "status", status)
    with f.settings(LIFECYCLE_READONLY="true"):
        probe(f, phase, "connection", attachment)
        if workload == "full":
            probe(f, phase, "exec", attachment)
            shell(f, phase, attachment)
        if (row, command, phase) == ("running", "up", "initial"):
            transport(f)
        if (row, command, phase) == ("missing-proxy", "up", "recovered"):
            proxy_environment(f)
    if compare_state:
        save("after")
    append(f.log / "observation-times", f"{key}|{phase}|{workload}|{started}|{time.time()}")
    append(f.log / "observations", f"{key}|{phase}|{status}|{attachment}|{workload}")


def service(f, *, collision=False):
    f.ssh("-o", "ConnectTimeout=5", f.dev, "true")
    if f.egress:
        network = subnet(f)
        url = proxy_url(network)
        require(
            f.ssh(f.dev, 'printf "%s" "$HTTP_PROXY"').stdout == url.encode(),
            "session proxy differs from live subnet",
        )
        f.podman(
            "exec",
            f.dev,
            "sh",
            "-c",
            'grep -F "$1" "$HOME/.curlrc" && grep -F "$1" "$HOME/.wgetrc"',
            "_",
            url,
        )
        if collision:
            require(network != f.first_subnet, "collision did not use fallback")


def cleanup(f, contract, policy):
    f.absent("container", f.dev, f.proxy)
    f.absent("network", *f.networks)
    for path in (
        f.generation,
        *f.state.glob(".ssh-generation.*"),
        *(
            f.state / p
            for p in (
                "key",
                "key.pub",
                "known_hosts",
                "known_hosts.old",
                "ssh_config",
                "sshd-runtime",
            )
        ),
    ):
        require(not os.path.lexists(path), f"SSH material survived cleanup: {path}")
    if contract != "stop" or policy in ("true", "none"):
        f.absent("volume", f.volume)
        require(
            not os.path.lexists(f.state / "home-setup-complete"),
            "setup record survived home removal",
        )
    else:
        f.present("volume", f.volume)
        f.marker("keep")
    if contract == "clean":
        require(not os.path.lexists(f.state), "state survived clean")
        f.absent("image", *f.images)
    elif f.unrelated:
        require(
            (f.state / "unrelated").read_text() == "unrelated runtime content\n",
            "stop removed unrelated content",
        )
    f.present("image", "jailbox-test-debian")
