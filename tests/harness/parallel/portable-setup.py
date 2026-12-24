"""Verify the macOS setup selects the installed GNU find for both shells and CI."""

import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[3]
with TemporaryDirectory() as directory:
    root = Path(directory).resolve()
    tools = root / "findutils/libexec/gnubin"
    tools.mkdir(parents=True)
    (tools / "find").symlink_to(shutil.which("find"))
    for name, command in [
        ("uname", "echo Darwin"),
        (
            "brew",
            'case "$1" in install) shift; printf "%s\\n" "$@" > packages;; --prefix) echo "$PWD/$2";; *) exit 1;; esac',
        ),
    ]:
        path = root / name
        path.write_text("#!/bin/sh\n" + command + "\n")
        path.chmod(0o755)
    result = subprocess.check_output(
        [
            "bash",
            "-c",
            """source "$1"
install_portable_tools >&2
command -v find
find "$PWD" -maxdepth 0 -printf '%f'
""",
            "bash",
            ROOT / "tests/ci/setup-portable.sh",
        ],
        cwd=root,
        env=dict(
            os.environ, PATH=f"{root}:{os.environ['PATH']}", GITHUB_PATH=str(root / "github-path")
        ),
        text=True,
    )
    assert result.splitlines() == [str(tools / "find"), root.name], result
    assert "findutils" in (root / "packages").read_text().splitlines()
    assert str(tools) in (root / "github-path").read_text().splitlines()
