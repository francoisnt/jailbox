"""Record the environment the frontend delegates to each public operation."""

from pathlib import Path
import os
import signal
import sys
import time


def interrupt(signum):
    print("home setup was interrupted", file=sys.stderr)
    print("cleaning", flush=True)
    time.sleep(float(env["FAKE_CLEANUP_SECONDS"]))
    print("finished", flush=True)
    sys.exit(128 + signum)


env = os.environ
name = sys.argv[1]
if name == "--version":
    print("jailbox " + env.get("FAKE_VERSION", "dev"))
    sys.exit(int(env.get("FAKE_VERSION_STATUS", 0)))
trace = env["FAKE_TRACE"]
with open(trace, "a") as stream:
    print("core:" + name, file=stream)
if name == "portal":
    sys.exit(3)
if name == "project-check":
    print(env.get("FAKE_DIRECTORY_CHECK", "ok fixture"))
    sys.exit(0)
if env.get("FAKE_WAIT") == "true":
    os.execlp("sleep", "sleep", "10")
if name == "up" and env.get("FAKE_INTERRUPT") == "true":
    signals = (signal.SIGHUP, signal.SIGINT, signal.SIGTERM)
    # Keep signals pending so none can arrive during a print or before the wait.
    signal.pthread_sigmask(signal.SIG_BLOCK, signals)
    print(f"core-pid={os.getpid()}\nready", flush=True)
    interrupt(signal.sigwait(signals))
Path(f"{trace}.{name}.env").write_bytes(
    b"".join(key + b"=" + value + b"\0" for key, value in os.environb.items())
)
if name == "up":
    print("up output")
    sys.exit(int(env.get("FAKE_UP_STATUS", 0)))
if name == "connection-info":
    sys.stdout.buffer.write(Path(env["FAKE_RECORDS"]).read_bytes())
    sys.exit(int(env.get("FAKE_CONNECTION_STATUS", 0)))
if name not in {"stop", "reset", "--clean", "shell", "exec", "validate", "status"}:
    sys.exit(98)
sys.exit(int(env.get("FAKE_RESULT", 0)))
