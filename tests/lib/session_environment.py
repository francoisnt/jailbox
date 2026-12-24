"""Observe ordinary noninteractive SSH and public exec in the same Debian home."""

import os
from pathlib import Path
import subprocess
import sys


def main(project, config, container, stage):
    jailbox = Path(__file__).resolve().parents[2] / "src/jailbox"
    cli = [jailbox, "--config", "config/runtime.conf", "exec", "--"]
    ssh = ["ssh", "-T", "-F", config, container]

    env = {key: value for key, value in os.environ.items() if not key.startswith("JAILBOX_CONFIG_")}

    def run(*args, data=b"", status=0):
        result = subprocess.run(
            args, cwd=project, env=env, input=data, capture_output=True, check=False, timeout=90
        )
        if result.returncode != status:
            raise RuntimeError(f"{args[0]} exited {result.returncode}: {result.stderr!r}")
        return result

    def manage(script, data=b""):
        return run("podman", "exec", "-i", container, "/bin/sh", "-ec", script, data=data)

    if stage == "fedora":
        run(*ssh, """PATH=/usr/bin:/bin bash -lc 'command -v image-shell >/dev/null'""")
        run(
            *ssh,
            """PATH=/venv/bin:$PATH bash -ic 'case ":$PATH:" in *:/venv/bin:*) exit 0;; *) exit 1;; esac'""",
        )
        return

    manage(
        "cd /home/jailbox; mkdir -m 700 saved-rc; if test -f .bashrc; then mv .bashrc saved-rc/; fi"
    )
    try:
        manage(
            "cd /home/jailbox; umask 077; cat > .bashrc",
            b"export STARTS=$((${STARTS:-0}+1))\nexport BASH_ENV=$HOME/saved-rc/extra-startup\n",
        )
        manage(
            "cd /home/jailbox; cat > saved-rc/extra-startup",
            b"echo unexpected-startup; cat >/dev/null\n",
        )
        plain = run(*ssh, "printenv STARTS")
        actual = run(*cli, "printenv", "STARTS")
        if actual.stdout != plain.stdout or plain.stdout != b"1\n":
            raise RuntimeError(f"SSH and exec startup counts {plain.stdout!r}, {actual.stdout!r}")
        payload = bytes(range(256)) * 257 + b"\n\n"
        result = run(*cli, "/bin/sh", "-c", "cat; exit 37", data=payload, status=37)
        if result.stdout != payload:
            raise RuntimeError("exec changed stdin or added output")
        if stage == "egress":
            manage('echo "unset HTTPS_PROXY" >> /home/jailbox/.bashrc')
            refused = run(*cli, "echo", "unexpected", status=1)
            if refused.stdout or b"live SSH proxy settings differ" not in refused.stderr:
                raise RuntimeError("attachment missed the broken SSH proxy environment")
    finally:
        manage(
            "cd /home/jailbox; rm -f .bashrc saved-rc/extra-startup; "
            "if test -f saved-rc/.bashrc; then mv saved-rc/.bashrc .; fi; rmdir saved-rc"
        )


if __name__ == "__main__":
    main(*sys.argv[1:])
