#!/usr/bin/env python3
"""Seed test-only trust preferences before the editor opens its window."""

from datetime import datetime, timezone
import os
from pathlib import Path
import subprocess
import sys
import tempfile

env = os.environ
editor = env["JAILBOX_TEST_EDITOR_REAL"]
args = sys.argv[1:]
if "--list-extensions" in args:
    os.execv(editor, [editor, *args])


def remote(*args, data=None):
    status = subprocess.run([env["JAILBOX_TEST_CLI"], "exec", "--", *args], input=data).returncode
    if status:
        sys.exit(status if status > 0 else 128 - status)


if env.get("JAILBOX_TEST_REQUIRE_HOME_SETUP") == "1":
    Path(env["JAILBOX_TEST_EDITOR_ATTEMPT_FILE"]).touch()
    remote("test", "-f", "/home/jailbox/.jailbox-test-home-setup")
if env.get("JAILBOX_TEST_SEED_SETTINGS", "1") == "1":
    remote(
        "bash",
        "-s",
        data=b"""set -euo pipefail
for server in .vscode-server .vscodium-server; do
    dir="$HOME/$server/data/Machine"
    mkdir -p "$dir"
    echo '{"security.workspace.trust.enabled":false,"task.allowAutomaticTasks":"on"}' > "$dir/settings.json"
done
""",
    )
options = []
if base := env.get("JAILBOX_TEST_EDITOR_LOG_DIR"):
    Path(base).mkdir(parents=True, exist_ok=True)
    logs = Path(tempfile.mkdtemp(prefix="launch.", dir=base))
    print(
        "Editor launch logs:",
        os.path.relpath(logs, env.get("JAILBOX_TEST_LOG_ROOT") or os.getcwd()),
        flush=True,
    )
    with (logs / "launcher.log").open("a") as stream:
        print(
            datetime.now(timezone.utc).strftime("[%Y-%m-%dT%H:%M:%SZ] Starting editor"),
            file=stream,
            flush=True,
        )
        for fd in (1, 2):
            os.dup2(stream.fileno(), fd)
    options = ["--log", "trace", "--logsPath", str(logs)]
os.execv(editor, [editor, *options, "--disable-workspace-trust", *args])
