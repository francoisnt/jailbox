from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

TESTS = Path(__file__).resolve().parents[2]
with TemporaryDirectory() as directory:
    root = Path(directory)
    for name in ("ci/capture-step.sh", "lib/logging.sh", "lib/gates.txt"):
        path = root / "tests" / name
        path.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy(TESTS / name, path)
    capture = root / "tests/ci/capture-step.sh"
    logs = root / "testlog/ci-setup"
    for gate in (TESTS / "lib/gates.txt").read_text().split():
        result = subprocess.run(
            [
                "bash",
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
        assert subprocess.run(["bash", capture, invalid, "setup", "true"]).returncode == 2
    result = subprocess.run(
        ["bash", capture, "portable", "shellcheck"],
        input=b"echo installing\nfalse | cat\necho unexpected\n",
        stdout=subprocess.PIPE,
    )
    assert result.returncode == 1, result
    assert result.stdout == (logs / "portable/shellcheck.log").read_bytes()
    assert b"installing" in result.stdout and b"unexpected" not in result.stdout
    assert (logs / "portable/setup.log").is_file()
