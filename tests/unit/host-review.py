#!/usr/bin/env python3
"""Exercise the public review protocol using a disposable Git and SSH fixture."""

import base64
import hashlib
import json
import os
import pathlib
import shutil
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[2]
CLI = ROOT / "src/jailbox"
CORE = ROOT / "src/libexec/jailbox-core"


def exercise(root):
    project = root / "host project"
    project.mkdir()
    state = root / "state"
    project_id = hashlib.sha256(os.fsencode(project)).hexdigest()[:12]
    relay = state / f"jailbox/projects/{project_id}/git-relay"
    relay.mkdir(parents=True, mode=0o700)
    relay.chmod(0o700)
    server = root / "server"
    server.mkdir()
    config = root / "ssh_config"
    config.write_text("Host fixture\n")
    (root / "key.pub").write_text("fixture generation\n")
    git = pathlib.Path(shutil.which("git")).resolve()
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    env.update(
        XDG_STATE_HOME=str(state),
        GIT_CONFIG_GLOBAL=os.devnull,
        GIT_CONFIG_NOSYSTEM="1",
        GIT_AUTHOR_NAME="Review Fixture",
        GIT_AUTHOR_EMAIL="review@example.invalid",
        GIT_COMMITTER_NAME="Review Fixture",
        GIT_COMMITTER_EMAIL="review@example.invalid",
        REVIEW_FIXTURE_GIT=str(git),
        REVIEW_FIXTURE_CLONE=str(relay / "clone"),
    )
    fake = root / "ssh"
    fake.write_text('#!/bin/sh\nexec "$REVIEW_FIXTURE_GIT" upload-pack "$REVIEW_FIXTURE_CLONE"\n')
    fake.chmod(0o700)
    env["PATH"] = f"{root}{os.pathsep}{env['PATH']}"

    def run(*args, cwd=project, stdin=None, status=0):
        result = subprocess.run(
            args,
            cwd=cwd,
            env=env,
            input=stdin,
            capture_output=True,
            check=False,
        )
        assert result.returncode == status, (args, result.stdout, result.stderr)
        return result.stdout

    def oid(*args, cwd=project):
        return run(git, "rev-parse", *args, cwd=cwd).strip().decode()

    run(git, "init", "-q", "--initial-branch=main", "--template=")
    (project / "tracked").write_text("initial\n")
    run(git, "add", "tracked")
    run(git, "commit", "-qm", "initial")
    base = oid("HEAD")
    run(CORE, "dev", "git-clone", relay, git, project)
    run(
        CORE,
        "dev",
        "git-prepare",
        relay,
        git,
        project,
        project_id,
        "hold",
        "false",
        "fixture",
        config,
        server,
        CORE,
        stdin=b"root\ttrue\nanchor\tjailbox.conf\n",
    )
    clone = relay / "clone"
    run(git, "switch", "-qc", "sandbox", cwd=clone)
    (clone / "jailbox.conf").write_text("candidate configuration\n")
    run(git, "add", "jailbox.conf", cwd=clone)
    run(git, "commit", "-qm", "candidate", cwd=clone)
    candidate = oid("HEAD", cwd=clone)

    helper = root / "git-remote-jailbox"
    helper.symlink_to(CORE)

    def prepare(*branch):
        raw = run(CLI, "review-prepare", *branch)
        assert raw.endswith(b"\n") and raw.count(b"\n") == 1
        result = json.loads(raw)
        assert base64.b64decode(result["branch"]) == b"sandbox"
        assert base64.b64decode(result["remote"]) == b"jailbox"
        assert result["candidate"] == candidate
        assert {"expected", "checkout", "sandbox_branch"}.isdisjoint(result)
        return result

    def apply(token):
        raw = run(CLI, "review-apply", "sandbox", candidate, token)
        assert raw.endswith(b"\n") and raw.count(b"\n") == 1
        reply = json.loads(raw)
        assert reply["result"] == "applied", reply

    run(CLI, "review-prepare", "a", "b", status=2)
    run(CLI, "review", "a", "b", status=2)
    run(CLI, "review-apply", "sandbox", candidate, "", "old-token", status=2)
    assert not run(git, "ls-remote", "jailbox", "refs/heads/sandbox")
    result = prepare()
    assert result["launch_inputs"] and result["token"]
    assert result["omitted_blobs"] == {}
    [commit] = result["commits"]
    assert (commit["id"], commit["parent"]) == (candidate, base)
    [change] = commit["changes"]
    assert change["review_required"] and change["status"] == "A"
    assert change["before"] == {"mode": "000000", "id": "0" * len(candidate)}
    assert base64.b64decode(change["path"]) == b"jailbox.conf"
    assert base64.b64decode(result["blobs"][change["after"]["id"]]) == b"candidate configuration\n"
    assert result["files"] == [{"path": change["path"], "status": "touched"}]

    run(git, "switch", "--detach", cwd=clone)
    run(CLI, "review-prepare", status=1)
    run(CLI, "review-prepare", "absent", status=1)
    token = prepare("sandbox")["token"]
    reject = run(CLI, "review", "sandbox", stdin=b"reject\n")
    assert b"Review rejected." in reject and oid("HEAD") == base
    assert not (relay / "approvals").exists()

    run(git, "switch", "sandbox", cwd=clone)
    before = run(git, "for-each-ref")
    index = (project / ".git/index").read_bytes()
    decline = run(CLI, "review", stdin=b"approve\nn\n")
    assert b"Recorded approval" in decline and b"git branch -- 'sandbox'" in decline
    assert run(git, "for-each-ref") == before and (project / ".git/index").read_bytes() == index
    assert not (project / "jailbox.conf").exists()

    # Yes creates a host branch at the exact candidate, leaving HEAD alone.
    approval = run(CLI, "review", "sandbox", stdin=b"approve\ny\n")
    assert b"[y/N]" in approval and oid("sandbox") == candidate and oid("HEAD") == base
    assert not (project / "jailbox.conf").exists()
    assert prepare()["commits"] == []
    helper.unlink()
    without_remote = json.loads(run(CLI, "review-prepare"))
    assert without_remote["remote"] == ""
    recorded = run(CLI, "review", stdin=b"approve\n")
    assert b"no usable review remote" in recorded and b"[y/N]" not in recorded
    helper.symlink_to(CORE)

    # Core accepts an earlier pending review even after the sandbox stops.
    # It retains the result independently of Git's review object store.
    config.unlink()
    before = run(git, "for-each-ref")
    apply(token)
    assert run(git, "for-each-ref") == before
    shutil.rmtree(relay / "retained-reviews")
    apply(token)
    run(git, "fetch", "jailbox")
    assert oid("refs/remotes/jailbox/sandbox") == candidate


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        exercise(pathlib.Path(temp).resolve())
    print("PASS: public host review records, refusals, explicit approval boundary")
