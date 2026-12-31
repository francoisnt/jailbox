"""Exercise indexed paths and file policy across the public CLI boundary."""

import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_fixture import ROOT, committed_project


def check(project):
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "JAILBOX_CONFIG_"))}
    env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

    def run(*args, settings=None, refusal=None):
        result = subprocess.run(
            args, cwd=project, env=env | (settings or {}), capture_output=True, text=True
        )
        if refusal:
            assert result.returncode and refusal in result.stderr, result
        else:
            result.check_returncode()
        return result.stdout

    committed_project(project)
    for folder in ("-option", "open"):
        (project / folder).mkdir(parents=True)
    (project / ".gitignore").write_text("*\n")
    (project / "dir,comma").touch()
    (project / "-option/*[literal]").touch()
    default = project / "jailbox.conf"
    default.write_text("UNKNOWN=invalid\n")
    core = ROOT / "bin/jailcore"
    settings = {"JAILBOX_CONFIG_DEV_IMAGE": "fixture"}
    run(
        core,
        "validate",
        settings=settings
        | {
            "JAILBOX_CONFIG_READONLY_PATHS_0": "dir,comma",
            "JAILBOX_CONFIG_READONLY_PATHS_1": "-option/*[literal]",
        },
    )
    run(core, "validate", settings=settings | {"JAILBOX_CONFIG_WRITABLE_PATHS_0": "dir,comma"})
    default.unlink()
    # A shell-local setting must stay outside the machine environment.
    run(
        "bash",
        "-c",
        'JAILBOX_CONFIG_UNKNOWN=ignored; exec "$@"',
        "bash",
        core,
        "validate",
        settings=settings,
    )
    frontend = ROOT / "bin/jailbox"
    for row in (
        "WRITABLE_PATHS=open,open",
        "WRITABLE_PATHS=jailbox.conf",
        "HIDDEN_PATHS=jailbox.conf",
    ):
        default.write_text(f"DEV_IMAGE=fixture\n{row}\n")
        run(
            frontend,
            "--config",
            "jailbox.conf",
            "validate",
            refusal="unknown setting 'HIDDEN_PATHS'" if "HIDDEN_PATHS" in row else None,
        )
    default.write_text("DEV_IMAGE=fixture\n")
    selected = project / "selected.conf"
    for reviewed in (False, True):
        selected.write_text(
            "DEV_IMAGE=fixture\nWRITABLE_PATHS=open\n"
            + ("REVIEW_REQUIRED_PATHS=jailbox.conf,selected.conf\n" if reviewed else "")
        )
        data = run(sys.executable, ROOT / "tests/lib/frontend_policy.py", project, selected)
        config = dict(item.split("=", 1) for item in data.split("\0") if item)

        def paths(key):
            return [
                v for k, v in sorted(config.items()) if k.startswith("JAILBOX_CONFIG_" + key + "_")
            ]

        assert paths("PROTECTION_ANCHORS") == ["jailbox.conf", "selected.conf"], config
        assert paths("REVIEW_REQUIRED_PATHS") == (
            ["jailbox.conf", "selected.conf"] if reviewed else []
        ), config
        assert paths("WRITABLE_PATHS") == ["open"], config
        run(core, "validate", settings=config)


with tempfile.TemporaryDirectory() as tmp:
    check(Path(tmp).resolve())
