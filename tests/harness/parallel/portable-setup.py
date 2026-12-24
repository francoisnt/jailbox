"""The Mac setup selects GNU find for both the current process and subsequent CI steps."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "ci"))
import host_setup as host

with TemporaryDirectory() as directory:
    root = Path(directory).resolve()
    tools = root / "findutils/libexec/gnubin"
    tools.mkdir(parents=True)
    (tools / "find").symlink_to(shutil.which("find"))
    with (
        patch.dict(os.environ, GITHUB_PATH=str(root / "github-path")),
        patch.object(host.platform, "system", return_value="Darwin"),
        patch.object(host.shutil, "which", return_value="/fixture/brew"),
        patch.object(host, "brew") as brew,
        patch.object(host, "output", side_effect=lambda *args: str(root / args[-1])),
    ):
        host.portable()
        assert "findutils" in brew.call_args.args
        assert (
            subprocess.check_output(["find", root, "-maxdepth", "0", "-printf", "%f"], text=True)
            == root.name
        )
        assert os.environ["PATH"].split(os.pathsep)[0] == str(tools)
        assert str(tools) in (root / "github-path").read_text().splitlines()
