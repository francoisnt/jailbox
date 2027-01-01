"""Install disposable external tools for tests of the ordinary public CLI."""

from pathlib import Path
import os
import sys
import shutil
import subprocess
from project_identity import prefix

ROOT = Path(__file__).resolve().parents[2]
TOOLS = ROOT / "tests/fixtures/cli"


def install_python(source, target, mode):
    # The restricted PATH in these tests need not include a Python interpreter.
    target.write_bytes(b"#!" + os.fsencode(sys.executable) + b" -ISB\n" + source.read_bytes())
    target.chmod(mode)


def install_editor_client(core, tools, *editors):
    fixtures = ROOT / "tests/fixtures/editor-client"
    install_python(fixtures / "core.py", core, 0o700)
    for name in editors:
        install_python(fixtures / "editor.py", tools / name, 0o700)
    shutil.copyfile(fixtures / "watcher-ssh.sh", tools / "ssh")
    (tools / "ssh").chmod(0o700)


def committed_project(project, *paths):
    """Give a disposable project its own history, independent of host Git settings."""
    env = {k: v for k, v in os.environ.items() if not k.startswith("GIT_")}
    env.update(GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")

    def git(*args):
        subprocess.run(["git", *args], cwd=project, env=env, check=True)

    git("init", "-q", "--template=", "-b", "main")
    # Background maintenance can outlive a commit and leave its lock file in
    # snapshots or copies of the project.
    git("config", "maintenance.auto", "false")
    if paths:
        git("add", "--", *paths)
    git(
        "-c",
        "user.name=Test",
        "-c",
        "user.email=test@example.invalid",
        "commit",
        "-qm",
        "baseline",
        "--allow-empty",
    )


def prepare(directory, project):
    engine = directory / "engine"
    engine.mkdir()
    folder = directory / "bin"
    folder.mkdir()
    for tool in ("podman", "ssh"):
        install_python(TOOLS / f"{tool}.py", folder / tool, 0o755)
    state = directory / "state with spaces"
    name = prefix(project)
    generation = state / "jailbox/projects" / name[-12:] / "ssh-generation"
    identity = directory / "git-identity"
    identity.write_text("[user]\n name = CLI Test\n email = cli@example.invalid\n")
    return dict(
        PATH=f"{folder}:{os.environ['PATH']}",
        XDG_STATE_HOME=str(state),
        GIT_CONFIG_GLOBAL=str(identity),
        GIT_CONFIG_NOSYSTEM="1",
        CONVERGENCE_ENGINE=str(engine),
        CONVERGENCE_PROJECT=str(project),
        CONVERGENCE_LOG=str(directory / "actions"),
        CONVERGENCE_IMAGE="1" * 64,
        CONVERGENCE_PROXY_IMAGE="2" * 64,
        JAILBOX_CONFIG_DEV_IMAGE="localhost/convergence",
        CONVERGENCE_TOOLS=str(TOOLS),
        CONVERGENCE_CONTAINER_PROGRAM=str(ROOT / "bin/native/jailbox-container"),
        CONVERGENCE_GENERATION=str(generation),
        CONVERGENCE_EXEC_PROJECT=str(engine),
        CONVERGENCE_FORWARD_ROOT=str(ROOT),
    )
