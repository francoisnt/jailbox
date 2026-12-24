"""Check ordered dispatch and log sharing with real Bash suite directories."""

import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import gates

lib = gates.ROOT / "tests/lib"
all_gates = ["lint", "portable", "runtime", "matrix", "editor", "relay"]


def fixture(results, directory, editor, suites, cancellation):
    gate = results.gate
    assert os.environ["JAILBOX_TEST_GATE"] == gate
    assert Path(os.environ["JAILBOX_TEST_RUN_DIR"]) == directory
    with (directory / "order").open("a") as stream:
        print(gate, file=stream)
    subprocess.run(
        [
            "bash",
            "-euc",
            """
        source "$1"
        test_suite_directory "$2" runtime fixture
        printf 'output\n' > "$TEST_SUITE_LOG_DIR/output"
        test_suite_directory "$2/child" runtime wrapper
        [[ $TEST_SUITE_LOG_DIR = "$2/child/testlog/"*/runtime/wrapper ]]
    """,
            "bash",
            lib / "logging.sh",
            gates.ROOT,
        ],
        check=True,
    )


with (
    tempfile.TemporaryDirectory() as tmp,
    patch.object(gates, "ROOT", Path(tmp)),
    patch.object(gates.Cancellation, "install"),
    patch.object(gates, "prerequisites"),
    patch.object(gates, "run_gate", fixture),
):
    root = Path(tmp)
    (root / "tests/lib").mkdir(parents=True)
    shutil.copy(lib / "gates.txt", root / "tests/lib")
    for selection in (["relay"], ["runtime", "matrix"], []):
        before = set((root / "testlog").glob("*"))
        with patch.dict(os.environ, GITHUB_ACTIONS="false"):
            assert gates.main(selection) == 0
        expected = selection or all_gates
        (directory,) = set((root / "testlog").glob("*")) - before
        assert re.fullmatch(r"\d{4}-\d\d-\d\d_\d\d-\d\d-\d\d\.\d{3}Z", directory.name)
        assert (directory / "order").read_text().splitlines() == expected
        for gate in expected:
            assert (directory / gate / "fixture/output").read_text() == "output\n"
    for selection in (["runtime", "unknown"], ["matrix", "matrix"]):
        assert gates.main(selection) == 1
    assert len(list((root / "testlog").iterdir())) == 3


# Address the runner alone. It owns forwarding cancellation and joining the
# foreground command before its CI transcript can be considered complete.
with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    (root / "tests/lib").mkdir(parents=True)
    (root / "scripts").mkdir()
    runner = root / "tests/run"
    shutil.copy(lib.parent / "run", runner)
    for module in ("gates.py", "gates.txt", "runner_log.py", "portable.py", "workers.py"):
        shutil.copy(lib / module, root / "tests/lib")
    tools = root / "bin"
    tools.mkdir()
    for tool in ("python3", "go", "shellcheck"):
        (tools / tool).symlink_to(sys.executable)
    (tools / "bash").symlink_to(shutil.which("bash"))
    env = {"PATH": str(tools), "GITHUB_ACTIONS": "true", "TMPDIR": tmp}
    result = subprocess.run([runner, "lint"], env=env, capture_output=True)
    assert result.returncode == 1
    (early,) = (root / "testlog").glob("*/lint/gate.log")
    assert "ruff is required for the lint gate" in early.read_text()
    (tools / "ruff").symlink_to(sys.executable)
    # Bash defers its trap while waiting for a foreground command. Have that
    # child announce readiness so it already belongs to the group receiving TERM.
    (root / "scripts/check-go.sh").write_text(
        """set -euo pipefail
trap 'echo cleanup; exit 0' TERM
python3 -c 'import time; print("ready", flush=True); time.sleep(15)'
"""
    )
    with subprocess.Popen([runner, "lint"], env=env, stdout=subprocess.PIPE) as process:
        try:
            for line in process.stdout:
                if line.endswith(b"] ready\n"):
                    break
            else:
                raise AssertionError("foreground suite did not start")
            process.terminate()
            transcript, _ = process.communicate(timeout=10)
            assert process.returncode == 143, transcript
            assert b"] cleanup\n" in transcript
        finally:
            if process.poll() is None:
                process.kill()
    (interrupted,) = set((root / "testlog").glob("*/lint/gate.log")) - {early}
    assert "cleanup" in interrupted.read_text()
    assert "lint/shellcheck" not in interrupted.read_text()
