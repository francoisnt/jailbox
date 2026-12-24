"""Run public SSH clients against the native container decoder and fixture responses."""

import os
import sys
import signal

env = os.environ
command = sys.argv[-1]


def log(key, line):
    if path := env.get("CONVERGENCE_" + key):
        with open(path, "a") as stream:
            print(line, file=stream)


def execute(*args):
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    os.execvp(args[0], args)


log("SSH_CALLS", command)
if "REVIEW_FIXTURE_CLONE" in env and sys.argv[-2:] == ["git-upload-pack", "/home/jailbox/project"]:
    execute(env["REVIEW_FIXTURE_GIT"], "upload-pack", env["REVIEW_FIXTURE_CLONE"])
if command.startswith("/usr/local/lib/jailbox/jailbox-container dev readiness "):
    sys.path.insert(0, env["CONVERGENCE_TOOLS"])
    import readiness

    sys.exit(readiness.main(sys.argv[2]))
if command.endswith("jailbox-container dev hold"):
    print("ready", flush=True)
    sys.stdin.buffer.read()
    sys.exit()
if "jailbox-container dev probe " in command:
    execute(
        sys.executable,
        "-I",
        "-B",
        env["CONVERGENCE_FORWARD_ROOT"] + "/tests/fixtures/forwarding/probe.py",
        os.path.dirname(os.path.dirname(sys.argv[2])) + "/forwarding",
        command.split()[-1],
    )
if command == "cd /home/jailbox/project && exec bash -il":
    assert "-tt" in sys.argv and "--" in sys.argv and os.isatty(0) and os.isatty(1)
    os.chdir(env.get("CONVERGENCE_SHELL_DIRECTORY", env["CONVERGENCE_ENGINE"]))
    execute("bash", "--noprofile", "--norc", "-il")
if command.startswith("/usr/local/lib/jailbox/jailbox-container dev exec /home/jailbox/project "):
    assert "-T" in sys.argv
    if path := env.get("CONVERGENCE_EXEC_WAIT"):
        with open(path, "w") as stream:
            print(os.getpid(), file=stream)
        execute(env["CONVERGENCE_REAL_SLEEP"], "30")
    import base64

    frame = command.split()[-1]
    if frame == base64.b64encode(b"/run/jailbox-sshd/home-setup\0").decode():
        frame = base64.b64encode(
            os.fsencode(env["CONVERGENCE_GENERATION"] + "/server/home-setup") + b"\0"
        )
    execute(
        env["CONVERGENCE_CONTAINER_PROGRAM"], "dev", "exec", env["CONVERGENCE_EXEC_PROJECT"], frame
    )
if env.get("CONVERGENCE_DRAIN_STDIN") == "true":
    sys.stdin.buffer.read()
log("SSH_LOG", command)
if env.get("CONVERGENCE_SSH_FAILURE") == "true":
    sys.exit(255)
if command.endswith("jailbox-container dev git-config") and (
    status := env.get("CONVERGENCE_GIT_CONFIG_STATUS")
):
    log("LOG", "git-config")
    if status == "3":
        print("Error: a sandbox Git remote already uses jailbox-check", file=sys.stderr)
    sys.exit(int(status))
if "jailbox-container dev downloader " in command:
    log("LOG", "sync")
