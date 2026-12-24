"""Install disposable external tools for tests of the ordinary public CLI."""

from pathlib import Path
import os
import sys
from project_identity import prefix

ROOT = Path(__file__).resolve().parents[2]
TOOLS = ROOT / "tests/fixtures/cli"


def prepare(directory, project):
    engine = directory / "engine"
    engine.mkdir()
    folder = directory / "bin"
    folder.mkdir()
    for tool in ("podman", "ssh"):
        target = folder / tool
        target.write_bytes(
            b"#!" + os.fsencode(sys.executable) + b" -ISB\n" + (TOOLS / f"{tool}.py").read_bytes()
        )
        target.chmod(0o755)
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
        CONVERGENCE_LOG=str(directory / "actions"),
        CONVERGENCE_IMAGE="1" * 64,
        CONVERGENCE_PROXY_IMAGE="2" * 64,
        JAILBOX_CONFIG_DEV_IMAGE="localhost/convergence",
        CONVERGENCE_TOOLS=str(TOOLS),
        CONVERGENCE_CONTAINER_PROGRAM=str(ROOT / "src/libexec/native/jailbox-container"),
        CONVERGENCE_GENERATION=str(generation),
        CONVERGENCE_EXEC_PROJECT=str(engine),
        CONVERGENCE_FORWARD_ROOT=str(ROOT),
    )


if __name__ == "__main__":
    directory = Path(sys.argv[1])
    project = directory / "project"
    project.mkdir()
    if len(sys.argv) > 2:
        import shutil

        runtime = directory / "runtime"
        (runtime / "libexec").mkdir(parents=True)
        shutil.copy(sys.argv[2], runtime / "libexec/jailbox-core")
        (runtime / "jailcore").symlink_to("libexec/jailbox-core")
        for path in ("container", "libexec/linux-amd64", "libexec/linux-arm64"):
            (runtime / path).symlink_to(ROOT / "src" / path)
    for key, value in prepare(directory, project).items():
        sys.stdout.buffer.write(os.fsencode(f"{key}={value}") + b"\0")
    sys.stdout.buffer.write(prefix(project).encode() + b"\0")
