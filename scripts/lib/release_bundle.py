"""Inspect release archives without installing or running their contents."""

import filecmp
import gzip
import os
from pathlib import Path
import subprocess
import tarfile
import zlib
from tempfile import TemporaryDirectory

from compatibility_history import TAG
from dependency_updates import PINNED_IMAGE_FILES, read_env, validate as validate_pin
from release_assets import CONTAINERS, archives, release_assets

PACKAGE_ERRORS = (
    OSError,
    EOFError,
    ValueError,
    subprocess.CalledProcessError,
    tarfile.TarError,
    zlib.error,
)
HOST_PROGRAMS = {
    "jailbox-core": "host/core/cmd/jailbox-core",
    "jailbox": "host/frontend/cmd/jailbox",
}
COMMANDS = {"jailcore": "libexec/jailbox-core", "jailbox": "libexec/jailbox"}
CONTAINER_FILES = {
    "container/Containerfile.wrapper",
    "container/runtime/bin/jailbox-start",
    "container/tinyproxy/tinyproxy.conf",
}
BUILD_ONLY = {
    "go.mod",
    "go.sum",
    "internal",
    "container/cmd",
    "container/internal",
    "host/core/cmd",
    "host/core/internal",
    "host/frontend/cmd",
} | {name.removeprefix("src/") for name in PINNED_IMAGE_FILES}
EXCLUDED = BUILD_ONLY | {
    "container/setup.sh",
    "container/select-user-id.awk",
    "container/checks",
    "container/runtime/bin/jailbox-write-editor-settings",
    "container/runtime/bin/jailbox-manage-proxy",
}


def check_version(version):
    if not TAG.fullmatch(version):
        raise ValueError(f"invalid version '{version}'")


def verify_program(binary, data, platform, package, stamp):
    # Go reads a regular file. Never extract paths or follow links from the archive.
    binary.write_bytes(data)
    info = subprocess.check_output(
        ["go", "version", "-m", binary], env=dict(os.environ, GOTOOLCHAIN="local"), text=True
    )
    lines = set(info.splitlines())
    if f"\tpath\tgithub.com/francoisnt/jailbox/{package}" not in lines:
        raise ValueError(f"wrong packaged program for {package}")
    system, arch = platform.split("-")
    settings = {
        f"\tbuild\t{value}" for value in (f"GOOS={system}", f"GOARCH={arch}", "CGO_ENABLED=0")
    }
    if not settings <= lines:
        raise ValueError(f"packaged program has invalid build settings for {platform}")
    if any(tag in info for tag in ("jailbox_matrix", "jailbox_integration")) or any(
        hook in data for hook in (b"LIFECYCLE_", b"CONVERGENCE_", b"SETUP_TEST_MV_FAILURE")
    ):
        raise ValueError(f"packaged program for {platform} includes lifecycle test hooks")
    # Trimmed Go metadata omits the linker stamp.
    if f"jailbox-build-version:{stamp}:".encode() not in data:
        raise ValueError(f"packaged program for {platform} is not stamped with {stamp}")


def image_files():
    root = Path(__file__).resolve().parents[2]
    pins = read_env(root / "versions.env")
    files = {}
    for source, (key, registry) in PINNED_IMAGE_FILES.items():
        image = validate_pin(key, pins.get(key))
        template = (root / source).read_bytes()
        rendered = template.replace(f"@{key}@".encode(), image.encode())
        if rendered.splitlines().count(f"FROM {registry}{image}".encode()) != 1:
            raise ValueError(f"invalid base image in {source}")
        files["libexec/images/" + Path(source).name] = rendered
    return files


def verify_archive(path, platform, version, installer, binary, images):
    stamp = version[1:]
    root = f"jailbox-{version}"
    programs = {f"libexec/{name}": (platform, package) for name, package in HOST_PROGRAMS.items()}
    for target in CONTAINERS:
        programs[f"libexec/{target}/jailbox-container"] = (
            target,
            "container/cmd/jailbox-container",
        )
    contents = {"VERSION": f"{stamp}\n".encode(), "install.sh": installer, **images}
    required = CONTAINER_FILES.union(programs, COMMANDS, contents)
    seen = set()
    with gzip.open(path) as stream, tarfile.open(fileobj=stream, mode="r:") as archive:
        for member in archive:
            relative = Path(member.name).relative_to(root)
            name = str(relative)
            if ".." in relative.parts or name in seen:
                raise ValueError(f"invalid archive path: {member.name}")
            seen.add(name)
            if (
                relative.suffix in {".go", ".py", ".pyc"}
                or relative.name in {"go.mod", "go.sum"}
                or name in EXCLUDED
                or any(str(parent) in EXCLUDED for parent in relative.parents)
            ):
                raise ValueError(f"unexpected release payload: {name}")
            if name in COMMANDS:
                if not member.issym() or member.linkname != COMMANDS[name]:
                    raise ValueError(f"missing or invalid public command: {name}")
            elif name in required:
                if not member.isfile():
                    raise ValueError(f"invalid release file: {name}")
                if name in programs:
                    if not member.mode & 0o100:
                        raise ValueError(f"non-executable packaged program: {name}")
                    verify_program(
                        binary, archive.extractfile(member).read(), *programs[name], stamp
                    )
                elif name in contents and archive.extractfile(member).read() != contents[name]:
                    raise ValueError(f"release {name} differs from selected release")
        # Consume the gzip trailer even when tar stopped at its end marker.
        while stream.read(65536):
            pass
    if missing := required - seen:
        raise ValueError(f"missing from {path.name}: {', '.join(sorted(missing))}")


def validate(version, directory):
    check_version(version)
    release_assets(version, directory)
    script = directory / "install.sh"
    subprocess.run(["bash", "-n", script], check=True)
    installer = script.read_bytes()
    pins = [line for line in installer.split(b"\n") if line.startswith(b"RELEASE_VERSION=")]
    if pins != [f'RELEASE_VERSION="{version}"'.encode()]:
        raise ValueError("release installer pin differs from selected version")
    images = image_files()
    with TemporaryDirectory() as temp:
        for platform, archive, latest in archives(version):
            if not filecmp.cmp(directory / archive, directory / latest, shallow=False):
                raise ValueError(f"latest archive differs from release archive for {platform}")
            verify_archive(
                directory / archive, platform, version, installer, Path(temp) / "program", images
            )
