"""Unverified source and the wrong installed Git must stop both integration tests."""

from pathlib import Path
import sys
import subprocess
from tempfile import TemporaryDirectory
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "ci"))
from check_minimum_git import build, exercise

with TemporaryDirectory() as directory, patch.object(subprocess, "run") as run:
    root = Path(directory)
    (root / "git-2.34.0.tar.xz").write_bytes(b"wrong archive")
    try:
        build(root)
    except ValueError as error:
        assert "checksum" in str(error)
    else:
        raise AssertionError("unverified Git was built")
    assert run.call_count == 1 and run.call_args.args[0][0] == "curl"
    run.reset_mock()
    with patch.object(subprocess, "check_output", return_value="git version 2.35.0"):
        try:
            exercise(root)
        except ValueError as error:
            assert "2.34.0" in str(error)
        else:
            raise AssertionError("used the wrong Git")
    run.assert_not_called()
    with patch.object(subprocess, "check_output", return_value="git version 2.34.0"):
        exercise(root)
        exercise(root)
    assert [call.args[0][-1] for call in run.call_args_list] == [
        "./host/core/internal/gitrelay",
        "./host/frontend/cmd/jailbox",
    ] * 2
    for call in run.call_args_list:
        assert call.args[0][:4] == ["go", "test", "-mod=readonly", "-count=1"]
        assert call.kwargs["env"]["PATH"].split(":")[0] == str(root / "bin")
        assert call.kwargs["check"]
