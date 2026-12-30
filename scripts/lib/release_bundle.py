"""Inspect release archives without installing or running their contents."""

import filecmp
import gzip
import os
import re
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
    "jailcore": "cmd/jailcore",
    "jailbox": "cmd/jailbox",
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
    # Match each helper's own Go build record. Host settings cannot
    # substitute for a missing helper, and Go can repeat the same record.
    if package == HOST_PROGRAMS["jailcore"]:
        records = re.findall(
            rb"path\tgithub.com/francoisnt/jailbox/cmd/jailbox-container\n"
            rb"((?:(?:mod|dep|=>|build)\t[^\n]*\n)+)",
            data,
        )
        for target in CONTAINERS:
            system, arch = target.split("-")
            required = {
                f"build\t{setting}".encode()
                for setting in ("CGO_ENABLED=0", f"GOOS={system}", f"GOARCH={arch}")
            }
            if not any(required <= set(record.splitlines()) for record in records):
                raise ValueError(f"missing embedded program for {target}")
    # Trimmed Go metadata omits the linker stamp.
    expected = 1 + len(CONTAINERS) if package == HOST_PROGRAMS["jailcore"] else 1
    if data.count(f"jailbox-build-version:{stamp}:".encode()) < expected:
        raise ValueError(f"packaged program for {platform} is not stamped with {stamp}")


def image_files():
    root = Path(__file__).resolve().parents[2]
    pins = read_env(root / "versions.env")
    sources = {
        "jailbox": ["cmd/jailbox/jailbox.conf.template"],
        "jailcore": ["cmd/jailcore/Containerfile.wrapper", "cmd/jailcore/tinyproxy/tinyproxy.conf"],
    }
    files = {
        program: {path: (root / path).read_bytes() for path in paths}
        for program, paths in sources.items()
    }
    for source, (key, registry) in PINNED_IMAGE_FILES.items():
        image = validate_pin(key, pins.get(key))
        template = (root / source).read_bytes()
        rendered = template.replace(f"@{key}@".encode(), image.encode())
        if rendered.splitlines().count(f"FROM {registry}{image}".encode()) != 1:
            raise ValueError(f"invalid base image in {source}")
        files[Path(source).parts[1]][source] = rendered
    return files


def verify_archive(path, platform, version, installer, binary, images):
    stamp = version[1:]
    root = f"jailbox-{version}"
    programs = {name: (platform, package) for name, package in HOST_PROGRAMS.items()}
    contents = {
        "VERSION": f"{stamp}\n".encode(),
        "install.sh": installer,
        "README.md": None,
        "LICENSE": None,
    }
    required = programs.keys() | contents.keys() | {"docs"}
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
                or (name not in required and name != "." and relative.parts[0] != "docs")
            ):
                raise ValueError(f"unexpected release payload: {name}")
            if name in (".", "docs"):
                if not member.isdir():
                    raise ValueError(f"invalid release directory: {name}")
            elif name in required:
                if not member.isfile():
                    raise ValueError(f"invalid release file: {name}")
                data = archive.extractfile(member).read()
                if name in programs:
                    if not member.mode & 0o100:
                        raise ValueError(f"non-executable packaged program: {name}")
                    verify_program(binary, data, *programs[name], stamp)
                    for source, expected in images[name].items():
                        if expected not in data:
                            raise ValueError(f"embedded {source} differs from selected release")
                elif contents[name] is not None and data != contents[name]:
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
