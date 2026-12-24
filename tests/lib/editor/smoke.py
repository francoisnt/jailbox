"""Real editor integration with a fresh workspace for each image."""

import argparse
import os
import shutil
import subprocess
import sys
from editor.cache import Cache
from editor.workflows import Editor
from workspace import NAMES, LIB, require_images
from stages import Pool, directory, metadata, run_meta, optional, display, cleanup
from runner_log import timestamp
import resource_ledger as ledger


def exercise(stage, binary, timeout, fill, *version):
    case = Editor(stage, binary, int(timeout))
    try:
        with stage.phase("fixture"):
            case.fixture()
            if stage.name == "egress":
                case.occupy()
            cache = Cache(case.editor, *version) if version else None
            seeded = cache and stage.name != "debian" and cache.seed(case)
        with stage.phase("launch"):
            case.launch()
            stage.check(True, "editor launch")
        with stage.phase("bootstrap"):
            case.ready(timeout=case.timeout if seeded else int(fill))
            stage.check(True, "extension host launched")
            if cache and not seeded:
                cache.capture(case)
        with stage.phase("proof-extension"):
            case.close()
            case.install()
            stage.check(True, "proof installed")
        with stage.phase("validation"):
            case.activate()
            case.validate()
            case.verify_settings()
            stage.check(True, "isolated settings on the reported endpoint")
        with stage.phase("workflows"):
            case.workflows()
        if stage.name == "debian":
            with stage.phase("git-relay"):
                case.relay()
        case.close()
    except BaseException as error:
        keep = False
        try:
            if isinstance(error, Exception):
                with cleanup():
                    case.diagnostics()
                keep = os.getenv("JAILBOX_KEEP_FAILED") == "1"
        finally:
            with cleanup():
                case.close()
            if keep:
                print("Keeping failed workspace", case.root)
            else:
                with cleanup(), stage.phase("cleanup"):
                    case.cleanup()
        raise
    with stage.phase("cleanup"):
        case.cleanup()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stages", nargs="*")
    args = parser.parse_args()
    editor = os.getenv("JAILBOX_EDITOR") or ("codium" if shutil.which("codium") else "code")
    binary = shutil.which(editor)
    if editor not in ("code", "codium") or not binary:
        parser.error("select an installed codium or code")
    if sys.platform != "darwin" and not (os.getenv("DISPLAY") or os.getenv("WAYLAND_DISPLAY")):
        parser.error("no graphical display session")
    timeout = os.getenv("JAILBOX_EDITOR_TIMEOUT") or "45"
    fill = os.getenv("JAILBOX_EDITOR_CACHE_FILL_TIMEOUT") or "300"
    cold = os.getenv("JAILBOX_EDITOR_COLD_BOOTSTRAP") or "0"
    if not all(x.isdecimal() and int(x) > 0 for x in (timeout, fill)) or cold not in ("0", "1"):
        parser.error("timeouts must be positive integers and cold bootstrap must be 0 or 1")
    available = [n for n in NAMES if n != "alpine" or editor == "codium"]
    names = args.stages or available
    if set(names) - set(available):
        parser.error(f"supported stages for {editor} are {available}")
    require_images(names, wrappers=cold == "0")
    logs = directory("editor", "editor")
    run_meta(logs)
    version = (
        subprocess.check_output([binary, "--version"], text=True).splitlines()[:3]
        if cold == "0"
        else optional(binary, "--version").splitlines()
    )
    extensions = optional(binary, "--list-extensions", "--show-versions").splitlines()
    remote = next(
        (
            x
            for x in extensions
            if x.startswith(("ms-vscode-remote.remote-ssh@", "jeanp413.open-remote-ssh@"))
        ),
        "",
    )
    metadata(
        logs,
        EDITOR_BIN=binary,
        EDITOR_VERSION=(version + [""])[0],
        EDITOR_COMMIT=(version + ["", ""])[1],
        EDITOR_REMOTE_EXTENSION=remote,
    )
    if cold == "0":
        cache = Cache(editor, *version)
        cache.prune()
    else:
        version = []
    path = ledger.begin("editor")
    subprocess.run(
        [
            sys.executable,
            LIB / "editor/build-proof-vsix.py",
            LIB.parent / "e2e/fixtures/proof-extension",
            logs / "jailbox-editor-proof.vsix",
        ],
        check=True,
    )

    def log(text):
        print(text, flush=True)
        with (logs / "editor-smoke.log").open("ab") as f:
            f.write(timestamp(os.fsencode(text)) + b"\n")

    log(f"Editor {editor}, stages {' '.join(names)}, cached attach {timeout}s, cold fill {fill}s")
    log("Cache bypassed" if cold == "1" else f"Cache {cache.root}")
    pool = Pool("editor", os.getenv("JAILBOX_TEST_GATE", "editor"), logs, names, path=path)
    keep = False
    try:
        status = pool.run(binary, timeout, fill, *version)
        keep = status != 0 and os.getenv("JAILBOX_KEEP_FAILED") == "1"
    finally:
        if keep:
            log(f"Keeping failed resources until next run, ledger {path}")
        else:
            with cleanup():
                ledger.sweep(path, runner=os.getpid(), label="editor")
    log(f"Results: {pool.passed} passed, {pool.failed} failed")
    if pool.failures:
        log("Failed stages: " + " ".join(pool.failures))
    log(f"Full logs: {display(logs)}")
    return status
