#!/usr/bin/env python3
"""Prepare pinned runner tools and collect runtime versions for GitHub Actions."""

import argparse
from datetime import datetime, timezone
import os
from pathlib import Path
import platform
import subprocess
import sys
from tempfile import TemporaryDirectory

sys.dont_write_bytecode = True
from host_setup import brew, output, prepend, run


def install(tool, version):
    temp = Path(os.environ["RUNNER_TEMP"])
    archive = temp / f"{tool}.tar.gz"
    arch = platform.machine()
    if tool == "shellcheck":
        if arch == "arm64":
            arch = "aarch64"
        folder = f"shellcheck-v{version}"
        url = f"koalaman/shellcheck/releases/download/v{version}/{folder}.{platform.system().lower()}.{arch}.tar.gz"
    else:
        folder = f"ruff-{arch}-unknown-linux-gnu"
        url = f"astral-sh/ruff/releases/download/{version}/{folder}.tar.gz"
    run("curl", "-fsSL", "--retry", "3", "https://github.com/" + url, "-o", archive)
    run("tar", "-xzf", archive, "-C", temp)
    run(temp / folder / tool, "--version")
    prepend(temp / folder)


def build_bash():
    prefix = Path(os.environ["RUNNER_TEMP"]) / "bash-4.4"
    with TemporaryDirectory() as directory:
        archive = Path(directory) / "bash-4.4.18.tar.gz"
        run(
            "curl",
            "-fsSL",
            "--retry",
            "3",
            "--retry-connrefused",
            "--connect-timeout",
            "20",
            "--max-time",
            "180",
            f"https://ftp.gnu.org/gnu/bash/{archive.name}",
            "-o",
            archive,
        )
        run("tar", "-xzf", archive, cwd=directory)
        source = Path(directory) / "bash-4.4.18"
        run("./configure", f"--prefix={prefix}", cwd=source)
        run("make", "-j2", cwd=source)
        run("make", "install", cwd=source)
    prepend(prefix / "bin")


def github_output(**values):
    with open(os.environ["GITHUB_OUTPUT"], "a") as stream:
        for key, value in values.items():
            print(f"{key}={value}", file=stream)


def runtime_versions():
    env = os.environ
    github_output(
        bash_version=output(
            "bash", "-c", 'echo "${BASH_VERSINFO[0]}.${BASH_VERSINFO[1]}.${BASH_VERSINFO[2]}"'
        ),
        podman_version=output("podman", "version", "--format", "{{.Client.Version}}"),
        tested_at=datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        run_url=f"{env['GITHUB_SERVER_URL']}/{env['GITHUB_REPOSITORY']}/actions/runs/{env['GITHUB_RUN_ID']}/attempts/{env['GITHUB_RUN_ATTEMPT']}",
    )


def mac_install():
    for formula, suffix in (("bash", "bin"), ("coreutils", "libexec/gnubin")):
        if subprocess.run(["brew", "list", formula], stdout=subprocess.DEVNULL).returncode:
            brew(formula)
        prepend(Path(output("brew", "--prefix", formula)) / suffix)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    tasks = parser.add_subparsers(dest="task", required=True)
    for tool in ("shellcheck", "ruff"):
        tasks.add_parser(tool).add_argument("version")
    for task in ("build-bash", "record-versions", "mac-install"):
        tasks.add_parser(task)
    args = parser.parse_args()
    try:
        if args.task == "build-bash":
            build_bash()
        elif args.task == "record-versions":
            runtime_versions()
        elif args.task == "mac-install":
            mac_install()
        else:
            install(args.task, args.version)
    except (OSError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
