"""CI only exposes runner tools and release metadata after successful preparation."""

import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "ci"))
import runner_tools as tools

with (
    TemporaryDirectory() as directory,
    patch.dict(
        os.environ,
        GITHUB_OUTPUT=str(Path(directory) / "outputs"),
        GITHUB_PATH=str(Path(directory) / "paths"),
        RUNNER_TEMP=directory,
        GITHUB_SERVER_URL="https://example.invalid",
        GITHUB_REPOSITORY="org/repo",
        GITHUB_RUN_ID="17",
        GITHUB_RUN_ATTEMPT="3",
    ),
):
    output = Path(os.environ["GITHUB_OUTPUT"])
    paths = Path(os.environ["GITHUB_PATH"])
    failure = subprocess.CalledProcessError(42, "fixture")
    with patch.object(tools, "output", side_effect=[failure]):
        try:
            tools.runtime_versions()
        except subprocess.CalledProcessError:
            pass
        assert not output.exists()
    with patch.object(tools, "output", side_effect=["5.3.0"]) as query:
        tools.runtime_versions()
        query.assert_called_once_with("podman", "version", "--format", "{{.Server.Version}}")
    fields = dict(line.split("=", 1) for line in output.read_text().splitlines())
    assert fields["podman_version"] == "5.3.0"
    assert fields["run_url"] == "https://example.invalid/org/repo/actions/runs/17/attempts/3"
    assert fields["tested_at"].endswith("Z")
    with patch.object(tools, "run", side_effect=[None, None, failure]):
        try:
            tools.install("ruff", "1.2.3")
        except subprocess.CalledProcessError:
            pass
        assert not paths.exists()
    with (
        patch.object(tools, "run") as run,
        patch.object(tools.platform, "machine", return_value="arm64"),
        patch.object(tools.platform, "system", return_value="Darwin"),
    ):
        tools.install("shellcheck", "1.2.3")
        assert (
            run.call_args_list[0]
            .args[4]
            .endswith("/v1.2.3/shellcheck-v1.2.3.darwin.aarch64.tar.gz")
        )
        assert paths.read_text().splitlines() == [str(Path(directory) / "shellcheck-v1.2.3")]
