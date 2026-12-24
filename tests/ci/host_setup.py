"""Test host dependencies and editor installation for Linux CI and local Macs."""

import os
from pathlib import Path
import platform
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from gates import minimum_git_job
from runner_log import ROOT

sys.path.insert(0, str(ROOT / "scripts/lib"))
from dependency_updates import EDITOR_KEYS, read_env, validate

EXTENSIONS = {"code": "ms-vscode-remote.remote-ssh", "codium": "jeanp413.open-remote-ssh"}


def run(*args, **kwargs):
    subprocess.run(args, check=True, **kwargs)


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def prepend(path):
    if target := os.environ.get("GITHUB_PATH"):
        with open(target, "a") as stream:
            print(path, file=stream)
    os.environ["PATH"] = f"{path}{os.pathsep}{os.environ['PATH']}"


def brew(*packages):
    run("brew", "install", *packages, env=dict(os.environ, HOMEBREW_NO_AUTO_UPDATE="1"))


def mac_portable():
    if not shutil.which("brew"):
        raise ValueError("Homebrew is required to install portable test dependencies")
    brew("bash", "coreutils", "findutils", "shellcheck", "python")
    for formula, suffix in (
        ("bash", "bin"),
        ("coreutils", "libexec/gnubin"),
        ("findutils", "libexec/gnubin"),
    ):
        prepend(Path(output("brew", "--prefix", formula)) / suffix)
    print(shutil.which("bash"))
    run("bash", "--version")
    if subprocess.run(
        [
            "bash",
            "-c",
            "(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))",
        ]
    ).returncode:
        raise ValueError("Bash 4.4 or newer is required")


def apt(*packages):
    run("sudo", "DEBIAN_FRONTEND=noninteractive", "apt-get", "install", "-y", *packages)


def install_packages(packages):
    if not packages:
        return
    # Only hosted runners have the image's unused, intermittently broken source.
    if os.environ.get("RUNNER_ENVIRONMENT") == "github-hosted":
        run(
            "sudo",
            "rm",
            "-f",
            "/etc/apt/sources.list.d/microsoft-prod.list",
            "/etc/apt/sources.list.d/microsoft-prod.sources",
        )
    run("sudo", "apt-get", "update")
    apt(*packages)


def portable():
    system = platform.system()
    if system == "Darwin":
        mac_portable()
    elif system == "Linux":
        tools = {
            "realpath": "coreutils",
            "shellcheck": "shellcheck",
            "python3": "python3",
            "/usr/sbin/sshd": "openssh-server",
            "ssh-agent": "openssh-client",
        }
        packages = [package for name, package in tools.items() if not shutil.which(name)]
        if minimum_git_job():
            packages.extend(
                [
                    "build-essential",
                    "libcurl4-openssl-dev",
                    "libssl-dev",
                    "zlib1g-dev",
                    "libexpat1-dev",
                    "xz-utils",
                ]
            )
        install_packages(packages)
        if not Path("/run/sshd").is_dir():
            run("sudo", "install", "-d", "-m", "0755", "/run/sshd")
    else:
        raise ValueError(f"unsupported portable test host: {system}")


def mac_machine():
    brew("podman", "qemu")
    name = os.environ.get("PODMAN_MACHINE_NAME") or "jailbox-ci"
    state = subprocess.run(
        ["podman", "machine", "inspect", name, "--format", "{{.State}}"],
        capture_output=True,
        text=True,
    )
    if state.returncode:
        run(
            "podman",
            "machine",
            "init",
            "--cpus",
            "2",
            "--memory",
            "4096",
            "--disk-size",
            "30",
            name,
            env=dict(os.environ, CONTAINERS_MACHINE_PROVIDER="qemu"),
        )
    elif state.stdout.strip().lower() == "running":
        return
    run("podman", "machine", "start", name)
    for _ in range(30):
        if not subprocess.run(["podman", "info"], capture_output=True).returncode:
            return
        time.sleep(2)
    raise ValueError("podman machine not ready after 60 seconds")


def install_remote_ssh(version):
    for attempt in range(1, 4):
        try:
            run("code", "--install-extension", f"{EXTENSIONS['code']}@{version}", "--force")
            return
        except subprocess.CalledProcessError as error:
            if attempt == 3:
                raise
            delay = attempt * 5
            print(
                f"Extension installation failed (attempt {attempt}/3, exit {error.returncode}); retrying in {delay}s.",
                file=sys.stderr,
            )
            time.sleep(delay)


def verify_editor(editor, version=None, extension_version=None):
    actual = output(editor, "--version")
    print(actual)
    if version and actual.partition("\n")[0] != version:
        raise ValueError(f"expected {editor} {version}")
    extension = EXTENSIONS[editor]
    options = []
    if extension_version:
        extension += "@" + extension_version
        options.append("--show-versions")
    if extension not in output(editor, "--list-extensions", *options).splitlines():
        raise ValueError(f"{editor} is missing {extension}")
    print(extension)


def linux_editors():
    pins = read_env(ROOT / "versions.env")
    for key in EDITOR_KEYS:
        validate(key, pins.get(key))
    code, remote = pins["CODE_VERSION"], pins["REMOTE_SSH_VERSION"]
    codium, opened = pins["CODIUM_VERSION"], pins["OPEN_REMOTE_SSH_VERSION"]
    with TemporaryDirectory() as directory:
        path = Path(directory)
        run(
            "curl",
            "-fsSL",
            f"https://update.code.visualstudio.com/{code}/linux-deb-x64/stable",
            "-o",
            path / "code.deb",
        )
        apt(path / "code.deb")
        install_remote_ssh(remote)
        run(
            "curl",
            "-fsSL",
            f"https://github.com/VSCodium/vscodium/releases/download/{codium}/codium_{codium}_amd64.deb",
            "-o",
            path / "codium.deb",
        )
        apt(path / "codium.deb")
        vsix = path / "open-remote-ssh.vsix"
        run(
            "curl",
            "-fsSL",
            f"https://open-vsx.org/api/jeanp413/open-remote-ssh/{opened}/file/jeanp413.open-remote-ssh-{opened}.vsix",
            "-o",
            vsix,
        )
        run("codium", "--install-extension", vsix, "--force")
    verify_editor("code", code, remote)
    verify_editor("codium", codium, opened)


def setup(host, editors):
    if host == "linux":
        install_packages(
            [
                "ca-certificates",
                "curl",
                "fuse-overlayfs",
                "git",
                "openssh-client",
                "openssl",
                "podman",
                "python3",
                "shellcheck",
                "slirp4netns",
                "uidmap",
                "wget",
                "xauth",
                "xvfb",
            ]
        )
    elif host == "macos":
        mac_portable()
        mac_machine()
    else:
        portable()
    run("python3", "--version")
    run("realpath", "--version")
    run("find", ".", "--version")
    run("shellcheck", "--version")
    if host != "portable":
        run("timeout", "--version")
        run("podman", "info")
        run("ssh", "-V")
    if editors and host == "linux":
        linux_editors()
    elif editors:
        for editor, cask in (("code", "visual-studio-code"), ("codium", "vscodium")):
            brew("--cask", cask)
            prepend(Path(output("brew", "--prefix")) / "bin")
            run(editor, "--install-extension", EXTENSIONS[editor], "--force")
            verify_editor(editor)
