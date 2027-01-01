"""Public terminal and transport checks on a running headless project."""

from contextlib import contextmanager
import os
from pathlib import Path
import signal
import subprocess
import sys

from runner_log import ROOT
from shell_connection import read_proxy

LIB = ROOT / "tests/lib"
EGRESS_HOSTS = ("*.ipify.org", "example.com", "*.wild.test")
POLICY = dict(
    JAILBOX_CONFIG_GIT_RELAY="hold",
    JAILBOX_CONFIG_PROTECTION_ANCHORS_0="jailbox.conf",
    JAILBOX_CONFIG_PROTECTION_ANCHORS_1="config/runtime.conf",
    JAILBOX_CONFIG_READONLY_PATHS_0="protected-policy",
)


@contextmanager
def profile(container):
    def write(script, *args):
        with script.open("rb") as stream:
            subprocess.run(["podman", "exec", "-i", container, *args], stdin=stream, check=True)

    def change(action):
        write(LIB / "sandbox/shell-profile.sh", "bash", "-s", "--", action)

    change("install")
    try:
        write(
            ROOT / "tests/fixtures/shell/login-profile.sh",
            "sh",
            "-c",
            'cat > "$HOME/.bash_profile"',
        )
        yield
    finally:
        original = sys.exc_info()[1]
        try:
            change("restore")
        except (OSError, subprocess.CalledProcessError) as error:
            if original is None:
                raise
            print(f"Profile restoration also failed: {error}", file=sys.stderr)


def machine_environment(clean, stage, image):
    frontend = stage == "frontend"
    env = clean | POLICY
    if stage == "debian":
        env["JAILBOX_CONFIG_DEV_CONTAINERFILE"] = "Containerfile"
    else:
        env["JAILBOX_CONFIG_DEV_IMAGE"] = image
    hosts = (
        ("example.com", "github.com", "release-assets.githubusercontent.com")
        if frontend
        else EGRESS_HOSTS
        if stage == "egress"
        else ()
    )
    env.update({f"JAILBOX_CONFIG_EGRESS_ALLOW_{i}": host for i, host in enumerate(hosts)})
    return env


def exercise(project, container, output, stage, image):
    frontend = stage == "frontend"
    clean = {k: v for k, v in os.environ.items() if not k.startswith("JAILBOX_CONFIG_")}
    env = machine_environment(clean, stage, image)
    cli = [ROOT / "bin/jailbox", "--config", "config/runtime.conf"]

    def run(*args, **options):
        return subprocess.run(args, cwd=project, env=clean, check=True, **options)

    def terminal(log, *options):
        run(
            sys.executable,
            LIB / "shell_terminal.py",
            "--cwd",
            project,
            "--output",
            log,
            *options,
            "--",
            *cli,
            "shell",
        )

    if frontend:
        args = ["", "space here", '"quoted"', "$literal", r"back\slash", "line\nend"]
        result = run(*cli, "exec", "printf", r"%s\0", *args, stdout=subprocess.PIPE)
        assert result.stdout == b"".join(os.fsencode(arg) + b"\0" for arg in args)
        data = b"binary\0stdin\xff\n"
        assert run(*cli, "exec", "cat", input=data, stdout=subprocess.PIPE).stdout == data
        output += ".shell"
    proxy = read_proxy(project, ROOT / "bin/jailcore", Path(output + ".connection-info"), env)
    Path(output + ".proxy").write_text(proxy + "\n")
    if not frontend:
        run(*cli, "exec", "--", "test", "-d", "/home/jailbox/project")
        terminal(output + ".basic")
    with profile(container):
        terminal(output, "--exercise", *(["--startup-only"] if frontend else []), "--proxy", proxy)
    if frontend:

        def snapshot():
            return run(
                "podman", "inspect", container, container + "-proxy", stdout=subprocess.PIPE
            ).stdout

        before = snapshot()
        config = project / "config/runtime.conf"
        original = config.read_bytes()
        try:
            config.write_bytes(original.replace(b"example.com", b"changed.example.com"))
            result = subprocess.run(
                [*cli, "exec", "touch", "/home/jailbox/project/attachment-must-not-run"],
                env=clean,
                cwd=project,
                capture_output=True,
            )
            assert result.returncode and b"jailbox stop" in result.stderr, result
            terminal(output + ".refused", "--expect", "refuse")
            assert snapshot() == before
        finally:
            config.write_bytes(original)
        run(*cli, "exec", "test", "!", "-e", "/home/jailbox/project/attachment-must-not-run")


if __name__ == "__main__":

    def interrupt(signum, frame):
        raise SystemExit(128 + signum)

    for sig in (signal.SIGTERM, signal.SIGINT, signal.SIGHUP):
        signal.signal(sig, interrupt)
    try:
        exercise(Path(sys.argv[1]), *sys.argv[2:])
    except subprocess.CalledProcessError as exc:
        sys.exit(exc.returncode if exc.returncode > 0 else 128 - exc.returncode)
