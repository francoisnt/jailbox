#!/usr/bin/env python3
"""Run the wrapper's default command with the native container program."""

import os
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
helper = ROOT / "src/libexec/native/jailbox-container"
# Omit the proxy input so validation stops before touching keys or starting sshd.
for version, expected in (
    ("dev", "missing jailbox SSH proxy configuration"),
    ("wrong version", "version mismatch (expected wrong version, found dev)"),
    (None, "version mismatch"),
):
    env = {"PATH": "/nonexistent"}
    if version is not None:
        env["JAILBOX_RUNTIME_VERSION"] = version
    result = subprocess.run(
        [os.fspath(helper), "bootstrap"], env=env, capture_output=True, text=True, check=False
    )
    assert result.returncode and not result.stdout and expected in result.stderr, result
