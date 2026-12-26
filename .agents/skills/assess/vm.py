"""Boot a verified Debian cloud image, then two independent pre-install snapshots."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import select
import signal
import sys
import socket
import subprocess
import tempfile


def key(name):
    subprocess.run(["ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", name], check=True)
    return Path(name + ".pub").read_text().strip()


def seed():
    public = key("control")
    host = key("host")
    Path("known_hosts").write_text(f"assessment {host}\n")
    config = {
        "users": [{"name": "assessor", "shell": "/bin/bash", "ssh_authorized_keys": [public]}],
        "ssh_keys": {"ed25519_private": Path("host").read_text(), "ed25519_public": host},
        "ssh_pwauth": False,
        "packages": [
            "podman",
            "nftables",
            "aardvark-dns",
            "dbus-user-session",
            "git",
            "curl",
            "openssl",
            "uidmap",
            "slirp4netns",
        ],
        "runcmd": [["loginctl", "enable-linger", "assessor"]],
    }
    Path("user-data").write_text("#cloud-config\n" + json.dumps(config))
    Path("meta-data").write_text("instance-id: jailbox-assessment\n")
    subprocess.run(
        [
            "genisoimage",
            "-quiet",
            "-o",
            "seed.iso",
            "-V",
            "cidata",
            "-J",
            "-r",
            "user-data",
            "meta-data",
        ],
        check=True,
    )


def boot(stage, base):
    disk = stage + ".qcow2"
    subprocess.run(
        ["qemu-img", "create", "-f", "qcow2", "-F", "qcow2", "-b", base, disk, "20G"], check=True
    )
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    here = Path.cwd()
    Path("ssh.conf").write_text(f"""Host guest
    HostName 127.0.0.1
    Port {port}
    User assessor
    HostKeyAlias assessment
    HostKeyAlgorithms ssh-ed25519
    UserKnownHostsFile "{here}/known_hosts"
    GlobalKnownHostsFile none
    StrictHostKeyChecking yes
    IdentityFile "{here}/control"
    IdentityAgent none
    IdentitiesOnly yes
    BatchMode yes
    ForwardAgent no
    ConnectTimeout 15
""")
    args = [
        "qemu-system-x86_64",
        "-machine",
        "pc,accel=tcg,smm=off",
        "-cpu",
        "Nehalem",
        "-smp",
        "2",
        "-m",
        "4096",
        "-display",
        "none",
        "-serial",
        f"file:{stage}.log",
        "-monitor",
        "stdio",
        "-no-reboot",
        "-drive",
        f"file={disk},format=qcow2,if=virtio",
        "-cdrom",
        "seed.iso",
        "-nic",
        f"user,model=virtio-net-pci,hostfwd=tcp:127.0.0.1:{port}-:22",
    ]
    with subprocess.Popen(args, stdin=subprocess.PIPE, stdout=subprocess.DEVNULL) as vm:
        try:
            print(
                f"{stage} (pid {vm.pid}). Use ssh -F {here}/ssh.conf guest once booted.", flush=True
            )
            print("Type next to power down and advance, or stop to discard.", flush=True)
            while not select.select([sys.stdin], [], [], 1)[0]:
                if vm.poll() is not None:
                    raise SystemExit(f"QEMU exited early with status {vm.returncode}")
            if sys.stdin.readline().strip() != "next":
                raise SystemExit("Assessment interrupted")
            vm.stdin.write(b"system_powerdown\n")
            vm.stdin.flush()
            vm.wait(timeout=120)
            if vm.returncode:
                raise SystemExit(f"QEMU failed with status {vm.returncode}")
        finally:
            if vm.poll() is None:
                vm.terminate()
                try:
                    vm.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    vm.kill()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("image", type=Path)
    parser.add_argument("sha512")
    args = parser.parse_args()
    image = args.image.resolve(strict=True)
    if os.getuid() == 0:
        parser.error("run unprivileged")
    with image.open("rb") as stream:
        if hashlib.file_digest(stream, "sha512").hexdigest() != args.sha512:
            parser.error("cloud image SHA-512 mismatch")
    os.umask(0o077)
    with tempfile.TemporaryDirectory(prefix="assess-") as private:
        os.chdir(private)
        seed()
        boot("prepare", image)
        Path("prepare.qcow2").chmod(0o400)
        for stage in ("first", "clean"):
            boot(stage, "prepare.qcow2")


if __name__ == "__main__":
    signal.signal(signal.SIGTERM, signal.default_int_handler)
    signal.signal(signal.SIGHUP, signal.default_int_handler)
    main()
