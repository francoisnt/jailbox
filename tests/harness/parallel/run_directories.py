"""Check ordered dispatch and log sharing with separate checkout directories."""

import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import time
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "lib"))
import gates
import runner_log
from runner_fixture import copy_runner

all_gates = ["lint", "portable", "runtime", "matrix", "editor", "relay"]


def fixture(results, directory, editor, suites, cancellation):
    gate = results.gate
    assert os.environ["JAILBOX_TEST_GATE"] == gate
    assert Path(os.environ["JAILBOX_TEST_RUN_DIR"]) == directory
    with (directory / "order").open("a") as stream:
        print(gate, file=stream)
    with patch.object(runner_log, "ROOT", gates.ROOT):
        suite = runner_log.suite_directory("runtime", "fixture")
        (suite / "output").write_text("output\n")
    child = gates.ROOT / "child" / gate
    with patch.dict(os.environ), patch.object(runner_log, "ROOT", child):
        assert (
            runner_log.suite_directory("runtime", "wrapper").parent.parent.parent
            == child / "testlog"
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
    for selection in (["relay"], ["runtime", "matrix"], []):
        # Run names have millisecond precision. Separate these in-process invocations.
        time.sleep(0.002)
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
    copy_runner(root)
    tools = root / "bin"
    tools.mkdir()
    # The build is a no-op here. Exercise cancellation in the next lint step.
    (root / "scripts/build-programs.sh").touch()
    for tool in ("python3", "go", "shellcheck", "bash"):
        (tools / tool).symlink_to(sys.executable)
    env = {"PATH": str(tools), "GITHUB_ACTIONS": "true", "TMPDIR": tmp}
    result = subprocess.run([runner, "lint"], env=env, capture_output=True)
    assert result.returncode == 1
    (early,) = (root / "testlog").glob("*/lint/gate.log")
    assert "ruff is required for the lint gate" in early.read_text()
    (tools / "ruff").symlink_to(sys.executable)
    (root / "scripts/check_go.py").write_text("""
import signal, time
def cleanup(*args):
    print("cleanup")
    raise SystemExit
signal.signal(signal.SIGTERM, cleanup)
print("ready", flush=True)
time.sleep(15)
""")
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
