"""Git relay fixtures and recovery evidence."""

import os
import sys
from .observe import LIB, REMOTE
from .processes import require


def prepare(f):
    f.configure(GIT_RELAY="hold", READONLY_PATHS_0="relay-baseline")
    if not f.origin.is_dir():
        (f.project / "relay-baseline").write_text("relay baseline\n")
        f.git("add", "relay-baseline")
        f.git("commit", "-qm", "relay lifecycle fixture")
        f.git("init", "-q", "--bare", "-b", "main", f.origin)
        f.git("remote", "add", "origin", f.origin)
        f.git("push", "-q", "origin", "HEAD:refs/heads/main")


def reconnect(f, mode):
    f.reset()
    prepare(f)
    if mode == "direct":
        f.configure(GIT_RELAY="direct")
    result = f.capture(
        sys.executable,
        "-B",
        LIB / "lifecycle_reconnection.py",
        mode,
        f.case,
        f.cli,
        f.project,
        f.dev,
        f.state,
    )
    require(result.returncode == 0, f"reconnection scenario failed: {result.stdout}")
    f.reset()


def registration_state(f):
    receipt = f.relay / "review-registration"
    return (
        (f.project / ".git" / "config").read_bytes(),
        f.git("for-each-ref"),
        receipt.read_bytes() if os.path.lexists(receipt) else None,
    )


def registration(f, present=True):
    receipt = f.relay / "review-registration"
    if present:
        require(
            f.git("config", "--get", "remote.jailbox.url") == "jailbox::" + f.hash
            and receipt.is_file(),
            "review registration was lost",
        )
    else:
        require(
            "jailbox" not in f.git("remote").splitlines() and not os.path.lexists(receipt),
            "registration survived rollback or clean",
        )
    require(
        f.git("config", "--get", "remote.origin.url") == str(f.origin),
        "ordinary host remote changed",
    )


def repositories(f):
    registration(f)
    require(
        (f.relay / "incoming").is_dir()
        and (f.relay / "served").is_dir()
        and any(f.relay.glob("mirror-*")),
        "missing relay repositories",
    )


def ready(f):
    repositories(f)
    require(
        (f.clone / "relay-baseline").read_text() == "relay baseline\n"
        and (f.clone / ".git").is_dir()
        and (f.relay / "manifest.json").is_file(),
        "incomplete Git relay",
    )
    f.podman(
        "exec",
        "-w",
        REMOTE,
        f.dev,
        "sh",
        "-c",
        "test ! -w relay-baseline && test -w .git/config && test -r /run/jailbox/path-policy.txt",
    )
    remote = f.ssh(f.dev, f"/usr/bin/git -C {REMOTE} config --local --get remote.origin.url")
    require(
        remote.stdout.strip() == b"ext::/usr/local/lib/jailbox/jailbox-container dev git origin %S",
        "wrong clone relay remote",
    )


def retained(f):
    require(
        (f.clone / "unpublished-marker").read_text() == "retained", "lost unpublished clone work"
    )


def resume_state(f):
    retained(f)
    repositories(f)


def resumed(f):
    ready(f)
    retained(f)
    f.marker("keep")
    f.ssh(f.dev, f"/usr/bin/git -C {REMOTE} fetch -q origin")


def absent(f):
    require(not os.path.lexists(f.clone), "new or cleaned clone survived")
    registration(f, False)
