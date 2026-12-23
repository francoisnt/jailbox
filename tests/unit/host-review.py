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
CORE = pathlib.Path(os.environ["CONVERGENCE_TEST_CORE"])


def exercise(root):
    project = root / "host project"
    project.mkdir()
    state = root / "state"
    project_id = hashlib.sha256(os.fsencode(project)).hexdigest()[:12]
    relay = state / f"jailbox/projects/{project_id}/git-relay"
    relay.mkdir(parents=True, mode=0o700)
    relay.chmod(0o700)
    generation = relay.parent / "ssh-generation"
    generation.mkdir(mode=0o700)
    server = generation / "server"
    server.mkdir()
    config = generation / "ssh_config"
    config.write_text("Host fixture\n")
    (generation / "key.pub").write_text("fixture generation\n")
    engine = root / "engine"
    engine.mkdir()
    shutil.copyfile(ROOT / "tests/fixtures/convergence/podman.sh", root / "podman")
    (root / "podman").chmod(0o700)
    git = pathlib.Path(shutil.which("git")).resolve()
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    env.update(
        XDG_STATE_HOME=str(state),
        GIT_CONFIG_GLOBAL=str(root / "global"),
        CONVERGENCE_ENGINE=str(engine),
        CONVERGENCE_LOG=str(root / "actions"),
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
    # Fetch locally so review publishes real mirror views. Only the push
    # address contains a credential, either explicit or from a global rewrite.
    secrets = (b"embedded-PRIVATE", b"rewrite-PRIVATE")
    forbidden = list(secrets)
    destinations = []

    def digest(*parts):
        return (
            hashlib.sha256(b"".join(str(len(v)).encode() + b":" + v for v in parts))
            .hexdigest()
            .encode()
        )

    for name, secret in zip(("embedded", "rewrite"), secrets, strict=True):
        upstream = root / f"{name}.git"
        run(git, "init", "-q", "--bare", "--template=", "--initial-branch=main", upstream)
        run(git, "push", "-q", upstream, "main")
        run(git, "remote", "add", name, upstream)
        if name == "embedded":
            address = b"https://user:" + secret + b"@example.invalid/repo"
            run(git, "remote", "set-url", "--push", name, address)
        else:
            address = b"https://example.invalid/repo?token=" + secret
            run(git, "config", "--global", f"url.{address.decode()}.pushInsteadOf", upstream)
        destinations.append(digest(address))
        forbidden.extend(
            (base64.b64encode(address), digest(address), digest(os.fsencode(upstream), address))
        )

    def check_retained_state():
        for path in state.rglob("*"):
            if path.is_file() and not path.is_symlink() and session not in path.parents:
                data = path.read_bytes()
                assert not any(value in data for value in forbidden), path.relative_to(state)

    run(CORE, "dev", "git-clone", relay, git, project)
    run(
        CORE,
        "dev",
        "git-prepare",
        relay,
        git,
        project,
        project_id,
        "direct",
        "false",
        "fixture",
        config,
        server,
        ROOT / "src/libexec/jailbox-core",
        stdin=b"root\ttrue\nanchor\tjailbox.conf\n",
    )
    [session] = generation.glob("git-relay-*")
    assert session.stat().st_mode & 0o777 == 0o700
    for filename in ("scope.json", "remotes"):
        assert (session / filename).stat().st_mode & 0o777 == 0o600
    remotes = (session / "remotes").read_bytes()
    assert secrets[0] in remotes and secrets[1] not in remotes
    scope = run(CORE, "dev", "git-scope", project, git, "false", "direct", relay).strip()
    assert len(scope) == 64
    forbidden.append(scope)
    private = (session / "scope.json").read_bytes()
    assert scope in private and all(value in private for value in destinations)
    check_retained_state()
    clone = relay / "clone"
    run(git, "switch", "-qc", "sandbox", cwd=clone)
    (clone / "jailbox.conf").write_text("candidate configuration\n")
    run(git, "add", "jailbox.conf", cwd=clone)
    run(git, "commit", "-qm", "candidate", cwd=clone)
    candidate = oid("HEAD", cwd=clone)

    helper = root / "git-remote-jailbox"
    helper.symlink_to(ROOT / "src/libexec/jailbox-core")

    def prepare(*branch):
        raw = run(ROOT / "src/jailcore", "review-prepare", *branch)
        assert raw.endswith(b"\n") and raw.count(b"\n") == 1
        result = json.loads(raw)
        assert base64.b64decode(result["branch"]) == b"sandbox"
        assert base64.b64decode(result["remote"]) == b"jailbox"
        assert result["candidate"] == candidate
        assert {"expected", "checkout", "sandbox_branch"}.isdisjoint(result)
        return result

    def host_snapshot():
        return (
            run(git, "for-each-ref", "refs/heads"),
            (project / ".git/index").read_bytes(),
            {
                p: p.read_bytes()
                for p in project.rglob("*")
                if ".git" not in p.parts and p.is_file()
            },
        )

    def apply(token):
        before = host_snapshot()
        raw = run(ROOT / "src/jailcore", "review-apply", "sandbox", candidate, token)
        assert raw.endswith(b"\n") and raw.count(b"\n") == 1
        reply = json.loads(raw)
        assert reply["result"] == "applied", reply
        assert host_snapshot() == before

    run(ROOT / "src/jailcore", "review-prepare", "a", "b", status=2)
    run(CLI, "review", "a", "b", status=2)
    run(ROOT / "src/jailcore", "review-apply", "sandbox", candidate, "", "old-token", status=2)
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
    run(ROOT / "src/jailcore", "review-prepare", status=1)
    run(ROOT / "src/jailcore", "review-prepare", "absent", status=1)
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
    approval = run(CLI, "review", "sandbox", stdin=b"y\n")
    assert (
        b"Recorded approval" not in approval
        and b"[y/N]" in approval
        and oid("sandbox") == candidate
        and oid("HEAD") == base
    )
    assert not (project / "jailbox.conf").exists()
    assert prepare()["commits"] == []
    helper.unlink()
    without_remote = json.loads(run(ROOT / "src/jailcore", "review-prepare"))
    assert without_remote["remote"] == ""
    recorded = run(CLI, "review", stdin=b"approve\n")
    assert b"no usable review remote" in recorded and b"[y/N]" not in recorded
    helper.symlink_to(ROOT / "src/libexec/jailbox-core")

    run(git, "switch", "-qc", "ordinary", cwd=clone)
    for i in range(20):
        (clone / f"ordinary-{i}").write_text("ordinary work\n")
    run(git, "add", ".", cwd=clone)
    run(git, "commit", "-qm", "ordinary changes", cwd=clone)
    for answer in (b"", b"\n", b"y", b"d\nn\n"):
        output = run(CLI, "review", "ordinary", stdin=answer)
        summary, _, options = output.partition(b"(d) diff")
        assert b"No approval needed." in output and b"(a) approve" not in output
        assert b"20 changes" in summary and b"ordinary-19" not in summary
        assert (b"ordinary-19" in options) == answer.startswith(b"d")
        run(git, "show-ref", "--verify", "--quiet", "refs/heads/ordinary", status=1)

    # Core accepts an earlier pending review even after the sandbox stops.
    # It retains the result independently of Git's review object store.
    assert len(list(relay.glob("mirror-*/jailbox-upstream-view"))) == 2
    check_retained_state()
    run(ROOT / "src/jailcore", "stop")
    assert not generation.exists()
    check_retained_state()
    run(CORE, "dev", "git-scope", project, git, "false", "direct", relay, status=1)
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
