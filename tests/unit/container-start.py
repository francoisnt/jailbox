#!/usr/bin/env python3
"""Run the wrapper's version handoff with the real shells and native helper."""

import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
helper = ROOT / "src/libexec/native/jailbox-container"
launcher = (ROOT / "src/container/runtime/bin/jailbox-start").read_text()
# Redirect only the installed executable. An empty PATH prevents starting a
# host daemon even when the host has sshd installed.
launcher = launcher.replace("/usr/local/lib/jailbox/jailbox-container", '"$HELPER"')
for shell in ("/bin/sh", "/bin/bash"):
    for version, expected in (
        ("dev", "sshd not found"),
        ("wrong version", "version mismatch (expected wrong version, found dev)"),
        (None, "JAILBOX_RUNTIME_VERSION"),
    ):
        env = {"HELPER": os.fspath(helper), "PATH": "/nonexistent"}
        if version is not None:
            env["JAILBOX_RUNTIME_VERSION"] = version
        result = subprocess.run(
            [shell, "-s"], input=launcher, env=env, capture_output=True, text=True, check=False
        )
        assert result.returncode and not result.stdout and expected in result.stderr, result
