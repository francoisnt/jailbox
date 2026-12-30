from pathlib import Path
import sys
import subprocess
from tempfile import TemporaryDirectory

TESTS = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(TESTS / "lib"))
from gates import GATES
from runner_fixture import copy_runner

with TemporaryDirectory() as directory:
    root = Path(directory)
    copy_runner(root, "tests/ci/ci_step.py")
    capture = root / "tests/ci/ci_step.py"
    logs = root / "testlog/ci-setup"
    for gate in GATES:
        result = subprocess.run(
            [
                sys.executable,
                capture,
                gate,
                "setup",
                "bash",
                "-c",
                "echo 'setup stdout'; echo 'setup stderr' >&2; exit 42",
            ],
            stdout=subprocess.PIPE,
        )
        assert result.returncode == 42, result
        assert result.stdout == (logs / gate / "setup.log").read_bytes()
        assert b"setup stdout" in result.stdout and b"setup stderr" in result.stdout
    assert (logs / "relay/setup.log").is_file()
    for invalid in ("unknown", "dev", "lint portable"):
        assert subprocess.run([sys.executable, capture, invalid, "setup", "true"]).returncode == 2
    result = subprocess.run(
        [sys.executable, capture, "portable", "shellcheck", "bash", "-euo", "pipefail", "-s"],
        input=b"echo installing\nfalse | cat\necho unexpected\n",
        stdout=subprocess.PIPE,
    )
    assert result.returncode == 1, result
    assert result.stdout == (logs / "portable/shellcheck.log").read_bytes()
    assert b"installing" in result.stdout and b"unexpected" not in result.stdout
    assert (logs / "portable/setup.log").is_file()
