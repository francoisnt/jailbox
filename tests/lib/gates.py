"""Gate selection, prerequisites, execution and CI reporting."""

from contextlib import ExitStack
from datetime import datetime, timezone
import os
import re
import shutil
import subprocess
import sys
import time

from portable import catalog, run_suites
from runner_log import LOG_ROOT, ROOT, Log, Results, run_directory
from workers import Cancellation, Cancelled

USAGE = """Usage: run [dev [SUITE ...]|GATE ...]

Runs every gate in order when no gate is named.
Name multiple gates to run them in the given order, sharing one log directory.
Runtime and matrix are independent gates; matrix prepares its own required images.

Development checks:
  dev [SUITE ...]  Go builds for all supported targets, Windows shared-package build,
                  Go formatting, native and cross-platform vet, native tests,
                  syntax, worktree ShellCheck, Ruff,
                  generated files, fast and named suites
                  Partial coverage; omits full ShellCheck and distribution

Test gates:
  lint      Full ShellCheck, Ruff, gofmt, and go vet
  portable  All product/harness tests, release tarball, and install lifecycle
  runtime   Checkout installation, wrapper/container security and headless CLI tests
  matrix    Full lifecycle state and interruption matrix with required image preparation
  editor    Build test images and verify a real Remote SSH editor session and task
  relay     Prepare test images and verify end-to-end Git relay and authentication
"""


def select(args):
    if args[:1] == ["dev"]:
        return ["dev"], catalog(ROOT / "tests", "dev", args[1:])
    # 11.5.1.6 moves the last Bash CI reader and replaces gates.txt with a Python list.
    gates = (ROOT / "tests/lib/gates.txt").read_text().split()
    if not gates:
        raise ValueError("empty gate list")
    selected = []
    for gate in args or gates:
        if gate not in gates:
            raise ValueError(f"unknown test gate: {gate} (expected one of: {' '.join(gates)})")
        if gate in selected:
            raise ValueError(f"duplicate test gate: {gate}")
        selected.append(gate)
    return selected, []


def require(tools, reason):
    for tool in tools:
        if not shutil.which(tool):
            raise ValueError(f"{tool} is required for {reason}")


def host_os():
    return subprocess.check_output(["uname", "-s"], text=True).strip()


def relay_prerequisites():
    try:
        system = host_os()
    except (OSError, subprocess.CalledProcessError):
        raise ValueError("could not determine host OS for the relay gate") from None
    if system != "Linux":
        raise ValueError("Linux is required for the relay gate")
    require(
        ("podman", "git", "ssh", "ssh-agent", "ssh-add", "ssh-keygen", "openssl"), "the relay gate"
    )
    try:
        version = subprocess.check_output(["git", "--version"], text=True)
    except (OSError, subprocess.CalledProcessError):
        raise ValueError("could not determine host Git version for the relay gate") from None
    # Match gitrelay.supportedGitVersion before any native tools are built.
    match = re.match(r"git version ([0-9]+)\.([0-9]+)(?:\.|\s|$)", version)
    if not match or tuple(map(int, match.groups())) < (2, 34):
        raise ValueError("host Git 2.34 or newer is required for the relay gate")


def editor_prerequisites(args):
    require(("podman",), "the editor gate")
    override = os.environ.get("JAILBOX_EDITOR")
    editor = override or ("codium" if shutil.which("codium") else "code")
    if editor not in ("code", "codium"):
        raise ValueError(f"invalid JAILBOX_EDITOR='{editor}' (expected codium or code)")
    if not shutil.which(editor):
        if override:
            raise ValueError(f"JAILBOX_EDITOR={editor} selects an editor that is not installed")
        raise ValueError("VSCodium or VS Code CLI is required for the editor gate")
    system = host_os()
    if system != "Darwin" and not (os.environ.get("DISPLAY") or os.environ.get("WAYLAND_DISPLAY")):
        if (
            system == "Linux"
            and os.environ.get("JAILBOX_UNDER_XVFB") != "1"
            and shutil.which("xvfb-run")
        ):
            os.environ["JAILBOX_UNDER_XVFB"] = "1"
            os.execlp("xvfb-run", "xvfb-run", "-a", str(ROOT / "tests/run"), *args)
        raise ValueError("a graphical display session or xvfb-run is required for the editor gate")
    return editor


def prerequisites(gates, args):
    require(("python3",), "test gates")
    require(("go",), "test gates (see src/go.mod for the Go series)")
    if "lint" in gates:
        require(("shellcheck", "ruff"), "the lint gate")
    if "portable" in gates:
        require(("shellcheck",), "the portable gate")
    if "dev" in gates:
        require(("shellcheck",), "development checks")
        require(("git",), "worktree ShellCheck")
        require(("ruff",), "development checks")
    if "runtime" in gates:
        require(("podman",), "the runtime gate")
    if "matrix" in gates:
        if host_os() != "Linux":
            raise ValueError("Linux is required for the matrix gate")
        require(("podman", "ssh", "ssh-keygen", "git"), "the matrix gate")
    if "relay" in gates:
        relay_prerequisites()
    if "editor" in gates:
        return editor_prerequisites(args)


def ci():
    return os.environ.get("GITHUB_ACTIONS") == "true"


def append(variable, text):
    if ci() and os.environ.get(variable):
        with open(os.environ[variable], "a") as stream:
            print(text, file=stream)


def run_gate(results, directory, editor, suites, cancellation):
    gate, log = results.gate, results.log
    scripts = ROOT / "scripts"
    tests = ROOT / "tests"

    def suite(label, *commands, **options):
        cancellation.check()
        log(f"RUN   {label}")
        start = time.monotonic()
        try:
            for command in commands:
                cancellation.run(log, command, **options)
        except (OSError, subprocess.CalledProcessError, Cancelled):
            results.record(label, 1, int(time.monotonic() - start))
            if label != "build-programs" and not cancellation.signum:
                append("GITHUB_OUTPUT", "test_failed=true")
            raise
        results.record(label, 0, int(time.monotonic() - start))

    def go(label, *commands, **target):
        env = dict(os.environ, CGO_ENABLED="0", GOTOOLCHAIN="local", GOWORK="off", **target)
        suite(label, *commands, cwd=ROOT / "src", env=env)

    if gate != "lint":
        option = "--check-platforms" if gate == "dev" else "--local"
        suite("build-programs", ["bash", scripts / "build-programs.sh", option])
    if gate in ("dev", "lint"):
        suite("go-check", ["bash", scripts / "check-go.sh"])
    if gate in ("dev", "portable"):
        # Subprocess inputs can change without invalidating Go's result cache.
        go(
            "go-test",
            ["go", "test", "-mod=readonly", "-count=1", "./..."],
            [
                "go",
                "test",
                "-mod=readonly",
                "-tags",
                "jailbox_matrix",
                "-count=1",
                "./host/core/internal/fault",
            ],
        )
        if gate == "dev":
            target = {"Linux": "darwin", "Darwin": "linux"}.get(host_os())
            if not target:
                raise ValueError("unsupported host for cross-platform Go vet")
            go("go-cross-vet", ["go", "vet", "-mod=readonly", "./..."], GOOS=target)
        elif (
            ci()
            and host_os() == "Linux"
            and int(subprocess.check_output(["bash", "-c", 'echo "${BASH_VERSINFO[0]}"'])) >= 5
        ):
            suite("minimum-git", ["bash", tests / "ci/check-minimum-git.sh"])
        go(
            "windows-shared-build",
            ["go", "build", "-mod=readonly", "./internal/...", "./host/frontend/..."],
            GOOS="windows",
            GOARCH="amd64",
        )
    if gate == "dev":
        suite("syntax", ["python3", tests / "portable/syntax.py"])
        suite("shellcheck-worktree", ["bash", scripts / "lint.sh", "--worktree"])
    if gate == "lint":
        suite("shellcheck", ["bash", scripts / "lint.sh"])
    if gate in ("dev", "lint"):
        suite(
            "ruff",
            ["ruff", "check", "--no-cache", "."],
            ["ruff", "format", "--no-cache", "--check", "."],
            cwd=ROOT,
        )
    if gate in ("dev", "portable"):
        suite(
            "generated-files",
            ["bash", scripts / "gen-tested-matrix.sh", "--check"],
            ["python3", scripts / "lib/public_api.py", "--check"],
        )
        if gate == "portable":
            suites = catalog(tests, gate)
        run_suites(ROOT, suites, directory / gate / "suites", results, cancellation)
        if gate == "portable" and not results.failed:
            suite("distribution", ["python3", tests / "portable/smoke.py"])
    elif gate == "runtime":
        suite("checkout-build", ["python3", tests / "integration/build-checkout.py"])
        suite("container-contract", ["python3", tests / "integration/wrapper-images.py"])
        suite("system/headless", ["python3", tests / "e2e/headless.py"])
        suite("system/image-sessions", ["python3", tests / "lib/image_sessions.py"])
    elif gate in ("matrix", "editor"):
        stages = ["debian"]
        if gate == "editor":
            if editor == "codium":
                stages.append("alpine")
            stages.append("fedora")
        suite(
            "wrapper-image-preparation",
            ["python3", tests / "integration/wrapper-images.py", "--prepare-only", *stages],
        )
        if gate == "matrix":
            suite("lifecycle-state", ["python3", tests / "integration/lifecycle-state.py"])
        else:
            suite("system/editor", ["python3", tests / "e2e/editor-smoke.py"])
    elif gate == "relay":
        suite("relay-image-preparation", ["python3", tests / "e2e/relay.py", "--prepare-only"])
        suite("system/relay", ["python3", tests / "e2e/relay.py"])
    elif gate != "lint":
        raise ValueError(f"no implementation for test gate: {gate}")


def execute(args, gates, suites, log, cancellation):
    editor = prerequisites(gates, args)
    directory = run_directory(ROOT)
    if not log.nested:
        os.environ.update(
            JAILBOX_TEST_LOG_ACTIVE="true",
            JAILBOX_TEST_LOG_SCRIPT=str(ROOT / "tests/run"),
            JAILBOX_TEST_LOG_ROOT=os.fsdecode(LOG_ROOT),
            JAILBOX_TEST_PROGRESS_TERMINAL=str(log.terminal).lower(),
        )
        append(
            "GITHUB_STEP_SUMMARY",
            "| Gate | Suites passed | Suites failed | Elapsed |\n| --- | ---: | ---: | ---: |",
        )
    log(f"Run logs: {directory}")
    log(f"jailbox tests · {datetime.now(timezone.utc):%Y-%m-%d} · UTC")
    for gate in gates:
        cancellation.check()
        os.environ["JAILBOX_TEST_GATE"] = gate
        log(f"jailbox test gate: {gate}")
        log(f"Working directory: {ROOT}")
        results = Results(gate, log)
        start = time.monotonic()
        try:
            run_gate(results, directory, editor, suites, cancellation)
        except (OSError, ValueError, subprocess.CalledProcessError, Cancelled) as error:
            if not results.failed:
                label = "suite-pool" if gate in ("portable", "dev") else "setup"
                results.record(label, 1, 0)
            if not isinstance(error, Cancelled):
                log(f"Error: {error}")
        elapsed = int(time.monotonic() - start)
        failures = f", {results.failed} failed" if results.failed else ""
        log(f"Gate {gate}: {results.passed} suite(s) passed{failures}")
        if gate == "dev" and not results.failed:
            log("Development checks passed — partial coverage (CI runs full portable).")
        log(f"Elapsed gate {gate}: {elapsed}s")
        if not log.nested:
            append(
                "GITHUB_STEP_SUMMARY",
                f"| {gate} | {results.passed} | {results.failed} | {elapsed}s |",
            )
        cancellation.check()
        if results.failed:
            return 1
    if len(gates) > 1:
        log(f"All gates passed: {' '.join(gates)}")
    return 0


def main(args):
    if args in (["--help"], ["-h"]):
        print(USAGE, end="")
        return 0
    cancellation = Cancellation()
    cancellation.install()
    try:
        gates, suites = select(args)
        outer = os.environ.get("JAILBOX_TEST_LOG_ACTIVE") != "true" and os.environ.get(
            "JAILBOX_TEST_LOG_SCRIPT"
        ) != str(ROOT / "tests/run")
        with ExitStack() as stack:
            capture = None
            if outer and ci() and len(gates) == 1:
                path = run_directory(ROOT) / gates[0]
                path.mkdir(exist_ok=True)
                capture = stack.enter_context((path / "gate.log").open("wb"))
            log = Log(capture, nested=not outer)
            try:
                return execute(args, gates, suites, log, cancellation)
            except (OSError, ValueError, subprocess.CalledProcessError) as error:
                log(f"Error: {error}")
                return 1
    except (OSError, ValueError) as error:
        print(f"Error: {error}", file=sys.stderr)
        return 1
    finally:
        cancellation.check()
