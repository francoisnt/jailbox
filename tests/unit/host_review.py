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
import sys

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "lib"))
from cli_fixture import prepare as cli_tools
from shell_terminal import Terminal

ROOT = pathlib.Path(__file__).resolve().parents[2]
CLI = ROOT / "bin/jailbox"
CORE = ROOT / "bin/jailcore"


def exercise(root):
    project = root / "host project"
    project.mkdir()
    tools = cli_tools(root, project)
    state = pathlib.Path(tools["XDG_STATE_HOME"])
    project_id = hashlib.sha256(os.fsencode(project)).hexdigest()[:12]
    relay = state / f"jailbox/projects/{project_id}/git-relay"
    generation = relay.parent / "ssh-generation"
    git = pathlib.Path(shutil.which("git")).resolve()
    env = {key: value for key, value in os.environ.items() if not key.startswith("GIT_")}
    env.update(tools)
    env.update(
        JAILBOX_CONFIG_GIT_RELAY="direct",
        JAILBOX_CONFIG_PROTECTION_ANCHORS_0="jailbox.conf",
        GIT_AUTHOR_NAME="Review Fixture",
        GIT_AUTHOR_EMAIL="review@example.invalid",
        GIT_COMMITTER_NAME="Review Fixture",
        GIT_COMMITTER_EMAIL="review@example.invalid",
        REVIEW_FIXTURE_GIT=str(git),
        REVIEW_FIXTURE_CLONE=str(relay / "clone"),
    )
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
    nested = project / "renamed-core"
    shutil.copy(CORE, nested)
    refused = subprocess.run([nested, "validate"], cwd=project, env=env, capture_output=True)
    assert refused.returncode and b"outside the forwarded project tree" in refused.stderr, refused
    nested.unlink()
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

    def check_retained_state(session):
        for path in state.rglob("*"):
            if path.is_file() and not path.is_symlink() and session not in path.parents:
                data = path.read_bytes()
                assert not any(value in data for value in forbidden), path.relative_to(state)

    # Only fail Git when serving a fetch from the local relay mirror.
    wrapper = root / "git"
    wrapper.write_text(
        '#!/bin/sh\ncase "$FAIL_TRANSFER:$*" in yes:*" upload-pack --strict "*) exit 42;; esac\n'
        'exec "$REVIEW_FIXTURE_GIT" "$@"\n'
    )
    wrapper.chmod(0o755)

    def transfer(remote, status):
        # Keep the worker's lifetime pipe (fd 3) open and supply its admission fd.
        reader, writer = os.pipe()
        try:
            result = subprocess.run(
                [
                    "/bin/sh",
                    "-c",
                    'exec "$@" 3<&0 4</dev/null </dev/null',
                    "worker",
                    CORE,
                    "service",
                    "dev",
                    "git-transfer",
                    relay,
                    remote,
                    "git-upload-pack",
                ],
                cwd=root,
                env={**env, "FAIL_TRANSFER": "yes"},
                stdin=reader,
                capture_output=True,
                timeout=30,
            )
        finally:
            os.close(reader)
            os.close(writer)
        assert result.returncode == status and not result.stderr, result
        return result.stdout

    run(CORE, "up")
    try:
        assert b"ERR unknown host Git remote" in transfer("unknown", 128)
        assert transfer("embedded", 42) == b""
        invalid = subprocess.run(
            [CORE, "service", "dev", "git-transfer"], env=env, capture_output=True
        )
        assert invalid.returncode == 1 and b"invalid Git check transfer arguments" in invalid.stderr
        [session] = generation.glob("git-relay-*")
        assert session.stat().st_mode & 0o777 == 0o700
        for filename in ("scope.json", "remotes"):
            assert (session / filename).stat().st_mode & 0o777 == 0o600
        remotes = (session / "remotes").read_bytes()
        assert secrets[0] in remotes and secrets[1] not in remotes
        scope = json.loads((session / "scope.json").read_bytes())["Scope"].encode()
        assert len(scope) == 64
        forbidden.append(scope)
        private = (session / "scope.json").read_bytes()
        assert scope in private and all(value in private for value in destinations)
        check_retained_state(session)
        clone = relay / "clone"
        run(git, "switch", "-qc", "sandbox", cwd=clone)
        (clone / "jailbox.conf").write_text("candidate configuration\n")
        run(git, "add", "jailbox.conf", cwd=clone)
        run(git, "commit", "-qm", "candidate", cwd=clone)
        candidate = oid("HEAD", cwd=clone)

        original_path = os.pathsep.join(
            entry
            for entry in env["PATH"].split(os.pathsep)
            if not os.access(pathlib.Path(entry) / "git-remote-jailbox", os.X_OK)
        )
        env["PATH"] = f"{CORE.parent}{os.pathsep}{original_path}"

        def prepare(*branch):
            raw = run(CORE, "review-prepare", *branch)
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
            raw = run(CORE, "review-apply", "sandbox", candidate, token)
            assert raw.endswith(b"\n") and raw.count(b"\n") == 1
            reply = json.loads(raw)
            assert reply["result"] == "applied", reply
            assert host_snapshot() == before

        run(CORE, "review-prepare", "a", "b", status=2)
        run(CLI, "review", "a", "b", status=2)
        run(CORE, "review-apply", "sandbox", candidate, "", "old-token", status=2)

        # Losing even just the record must suspend the active relay. Consent
        # survives the missing config and a later launch failure.
        def suspended():
            assert b"Run 'jailbox' first" in transfer("embedded", 128)
            for args in ([CLI, "review"], [git, "fetch", "jailbox"]):
                result = subprocess.run(args, cwd=project, env=env, input=b"", capture_output=True)
                assert result.returncode and b"Run 'jailbox' first" in result.stderr, result

        (relay.parent / "project-identity").unlink()
        suspended()
        with Terminal(
            [CLI, "exec", "true"], project, root / "recover", env=env, stderr_tty=True
        ) as tty:
            tty.send(b"yes\n")
            tty.finish(expected=1)
        assert b"jailbox.conf is required" in tty.data
        suspended()
        env["CONVERGENCE_SESSION_RESULT"] = "hardening"
        run(CORE, "up", status=1)
        del env["CONVERGENCE_SESSION_RESULT"]
        suspended()
        run(CORE, "up")
        assert transfer("embedded", 42) == b""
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
        assert (
            base64.b64decode(result["blobs"][change["after"]["id"]]) == b"candidate configuration\n"
        )
        assert result["files"] == [{"path": change["path"], "status": "touched"}]

        run(git, "switch", "--detach", cwd=clone)
        run(CORE, "review-prepare", status=1)
        run(CORE, "review-prepare", "absent", status=1)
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
        env["PATH"] = original_path
        without_remote = json.loads(run(CORE, "review-prepare"))
        assert without_remote["remote"] == ""
        recorded = run(CLI, "review", stdin=b"approve\n")
        assert b"no usable review remote" in recorded and b"[y/N]" not in recorded
        env["PATH"] = f"{CORE.parent}{os.pathsep}{original_path}"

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
        check_retained_state(session)
        run(CORE, "stop")
        assert not generation.exists()
        check_retained_state(session)
        before = run(git, "for-each-ref")
        apply(token)
        assert run(git, "for-each-ref") == before
        shutil.rmtree(relay / "retained-reviews")
        apply(token)
        run(git, "fetch", "jailbox")
        assert oid("refs/remotes/jailbox/sandbox") == candidate
    finally:
        if generation.exists():
            run(CORE, "stop")


if __name__ == "__main__":
    with tempfile.TemporaryDirectory() as temp:
        exercise(pathlib.Path(temp).resolve())
    print("PASS: public host review records, refusals, explicit approval boundary")
