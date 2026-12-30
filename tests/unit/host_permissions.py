#!/usr/bin/env python3
"""Check both launch paths against a public CLI double and real Git settings."""

import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_fixture import install_editor_client, prepare

ROOT = Path(__file__).resolve().parents[2]


def exercise(root):
    project = root / "checkout"
    project.mkdir()
    alias = root / "alias"
    alias.symlink_to(project)
    project_id = hashlib.sha256(os.fsencode(project)).hexdigest()[:12]
    trace = root / "calls"
    records = root / "records"
    state = root / "state"
    grants = state / "jailbox/permissions"
    install_editor_client(root / "jailcore", root, "code")
    env = {k: v for k, v in os.environ.items() if not k.startswith(("GIT_", "JAILBOX_CONFIG_"))}
    env.update(
        PATH=str(root) + os.pathsep + os.environ["PATH"],
        HOME=str(root),
        XDG_STATE_HOME=str(state),
        FAKE_TRACE=str(trace),
        FAKE_RECORDS=str(records),
        GIT_CONFIG_NOSYSTEM="1",
        GIT_CONFIG_GLOBAL=os.devnull,
    )
    config = project / "jailbox.conf"

    cli = root / "jailbox"
    shutil.copy(ROOT / "bin/jailbox", cli)

    # Replay the frontend's exact request with ordinary jailcore. Stop at
    # the first image probe so no host script or remote transfer can run.
    tools = prepare(root, project)

    def matches_launch():
        entries = Path(f"{trace}.up.env").read_bytes().split(b"\0")
        request = dict(
            os.fsdecode(v).split("=", 1)
            for v in entries
            if v.startswith((b"_JAILBOX_LAUNCH_CHECK=", b"JAILBOX_CONFIG_"))
        )
        assert request["_JAILBOX_LAUNCH_CHECK"]
        run_env = {
            **env,
            **tools,
            **request,
            "JAILBOX_CONFIG_DEV_IMAGE": "fixture",
            "CONVERGENCE_FAIL_PROBE": "true",
        }
        actions = Path(tools["CONVERGENCE_LOG"])
        actions.write_text("")
        result = subprocess.run(
            [ROOT / "bin/jailcore", "up"], cwd=project, env=run_env, capture_output=True
        )
        assert result.returncode == 1 and b"SENSITIVE" not in result.stderr
        if b"host permission inputs changed before launch" in result.stderr:
            assert not actions.read_bytes()
            return False
        assert (
            b"could not check development image" in result.stderr
            and actions.read_text() == "probe\n"
        ), result.stderr
        return True

    def launch(answer="", *, status=0, editor=False, mode="off", filtered=False):
        trace.write_text("")
        proxy = "http://10.0.0.2:8888" if filtered else ""
        records.write_bytes(
            f"ssh_config\t/test/config\0ssh_host\ttest\0remote_path\t/project\0project_id\t{project_id}\0proxy_url\t{proxy}\0git_relay\t{mode}\0ephemeral_home\ttrue\0".encode()
        )
        result = subprocess.run(
            [cli] if editor else [cli, "--no-editor"],
            capture_output=True,
            text=True,
            input=answer,
            env=env,
            cwd=alias,
        )
        text = result.stdout + result.stderr
        assert "SENSITIVE" not in text
        assert result.returncode == status, (result.returncode, text)
        calls = [line for line in trace.read_text().splitlines() if line.startswith("core:")]
        if status:
            assert calls == (["core:up"] if status == 43 else []), calls
        else:
            assert calls == ["core:up", "core:connection-info"]
            assert "ephemeral" in text
            assert ("independent Git clone" if mode != "off" else "direct mount") in text
            assert ("example.com" if filtered else "send data to the internet") in text
            if editor and filtered:
                assert "update.code.visualstudio.com" in text
            if mode != "off":
                assert "host networking" in text
        return text

    for invalid in (
        "GIT_RELAY=invalid",
        "GIT_RELAY_PROJECT_CONFIG=1",
        "GIT_RELAY_ALLOW=SENSITIVE",
        "GIT_RELAY_ALLOW=force-default",
    ):
        config.write_text(invalid)
        assert "invalid " + invalid.split("=")[0] in launch(status=1)

    for editor in (False, True):
        config.write_text("EDITOR=code\nEGRESS_ALLOW=example.com\n")
        launch(editor=editor, filtered=True)
        env["FAKE_UP_STATUS"] = "43"
        launch(status=43, editor=editor)
        del env["FAKE_UP_STATUS"]
        config.write_text("EDITOR=code\nSETUP_INPUT_SCRIPT=input\nHOME_SETUP_SCRIPT=recipient\n")
        for script in ("input", "recipient"):
            (project / script).write_text(f"#!/bin/sh\n# {editor}\n")
            (project / script).chmod(0o755)
        launch("\n", status=1, editor=editor)
        assert "SETUP_INPUT_SCRIPT" in launch("yes\n", editor=editor)
        launch(editor=editor)
        assert matches_launch()

    # A second checkout with identical setup scripts has its own grants.
    original = project
    project = root / "second"
    shutil.copytree(original, project)
    alias.unlink()
    alias.symlink_to(project)
    launch(status=1)
    project = original
    alias.unlink()
    alias.symlink_to(original)
    assert grants.stat().st_mode & 0o777 == 0o700
    for file in grants.iterdir():
        assert file.name.startswith(project_id) and file.stat().st_mode & 0o777 == 0o600

    for name in ("provide", "setup", "other"):
        (project / name).write_text("#!/bin/sh\n")
        (project / name).chmod(0o755)
    for name, changed in (
        ("setup", None),
        ("other", None),
        ("other", "other"),
        ("other", "provide"),
    ):
        config.write_text(f"SETUP_INPUT_SCRIPT=provide\nHOME_SETUP_SCRIPT={name}\n")
        if changed:
            (project / changed).write_text("#!/bin/sh\n# changed\n")
        if changed:
            assert not matches_launch()
        prompt = launch("yes", status=1)
        assert "provide" in prompt and name in prompt
        launch("y\n")
        launch()
        assert matches_launch()

    def git(*args):
        subprocess.run(["git", *args], cwd=project, env=env, check=True)

    git("init", "-q", "--template=", "--initial-branch=main")
    git(
        "-c",
        "user.name=Test",
        "-c",
        "user.email=test@example.invalid",
        "commit",
        "--allow-empty",
        "-qm",
        "base",
    )
    mode_file = state / "jailbox/launch-modes" / project_id
    mount = grants / f"{project_id}-mount"
    for editor in (False, True):
        config.write_text("EDITOR=code\nGIT_RELAY=off\n")
        for reply in ("", "n\n", "yes"):
            assert "original Git checkout" in launch(reply, status=1, editor=editor)
        assert "Git metadata" in launch("yes\n", editor=editor)
        assert matches_launch()
        config.write_text(
            "EDITOR=code\nGIT_RELAY=off\nWRITABLE_PATHS=one,two\nREADONLY_PATHS=one/private\n"
        )
        launch(editor=editor)
        assert (
            b"JAILBOX_CONFIG_READONLY_PATHS_0=one/private" in Path(f"{trace}.up.env").read_bytes()
        )
        config.write_text("bad launch configuration")
        for command in ("stop", "reset", "--clean"):
            for answer, fail in (("yes\n", True), ("", False), ("n\n", False), ("yes\n", False)):
                if command == "stop" and not answer.startswith("yes"):
                    continue
                trace.write_text("")
                result = subprocess.run(
                    [cli, command],
                    input=answer,
                    text=True,
                    capture_output=True,
                    cwd=project,
                    env=dict(env, FAKE_RESULT="42" if fail else "0"),
                )
                called = answer.startswith("yes")
                assert trace.read_text() == (f"core:{command}\n" if called else "")
                assert result.returncode == (42 if fail else 0 if called else 1)
                if command != "stop":
                    assert (
                        "home" in result.stderr and "remembered host permissions" in result.stderr
                    )
                    assert ("unpublished" in result.stderr) == (command == "--clean")
                assert mode_file.exists() == (fail or not called)
                assert mount.exists() == (fail or not called or command == "stop")
            config.write_text("EDITOR=code\nGIT_RELAY=off\n")
            if command != "stop":
                launch(status=1, editor=editor)
                if command == "--clean":
                    break
            launch("yes\n" if command == "reset" else "", editor=editor)
            config.write_text("invalid")

    git("remote", "add", "origin", "git@example.com:team/repo.git")
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\n")
    for command in ("first", "second"):
        git("config", "core.sshCommand", command)
        if command == "second":
            assert not matches_launch()
        warning = launch(status=1)
        assert all(
            word in warning
            for word in (
                "GIT_RELAY_PROJECT_CONFIG=true",
                ".git/config",
                "linked worktree",
                "fetch address",
                "helper",
                "URL rewriting",
                "jailbox stop",
                "separate approval",
                "jailbox review",
            )
        )
        launch("y\n", mode="hold")
        launch(mode="hold")
        assert matches_launch()
    config.write_text("GIT_RELAY=direct\nGIT_RELAY_ALLOW=tags,delete\n")
    for address in ("git@example.com:team/repo.git", "https://example.com/next.git"):
        git("remote", "set-url", "origin", address)
        if address.startswith("https"):
            assert not matches_launch()
        prompt = launch("n\n", status=1)
        assert "example.com" in prompt and "tags,delete" in prompt
        launch("yes\n", mode="direct")
        env["SSH_AUTH_SOCK"] = str(root / "different-agent")
        launch(mode="direct")
        assert matches_launch()
    before = {p.name: p.read_bytes() for p in grants.iterdir()}
    for address in (
        "https://SENSITIVE:password@example.org/repo",
        "https://example.org/repo?token=SENSITIVE",
        "custom::SENSITIVE",
    ):
        git("remote", "set-url", "origin", address)
        for _ in range(2):
            text = launch("y\n", mode="direct")
            assert "cannot be saved" in text
            if address.startswith("https"):
                assert "example.org" in text
            launch(status=1)
        assert before == {p.name: p.read_bytes() for p in grants.iterdir()}

    # The full replayed settings fingerprint is reusable even when a rewrite
    # contains credentials. The explicit push URL does not use this rewrite.
    git("remote", "set-url", "origin", "https://fetch.example.com/repo")
    git("remote", "set-url", "--push", "origin", "https://push.example.com/repo")
    git("config", "credential.helper", "store")
    git("config", "url.helper::SENSITIVE.insteadOf", "helper-alias:")
    git("config", "core.sshCommand", "ssh -i ~/.ssh/key")
    git("config", "url.https://user:SENSITIVE@example.com/.insteadOf", "https://fetch.example.com/")
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\n")
    launch("y\n", mode="hold")
    launch(mode="hold")
    assert matches_launch()
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\nGIT_RELAY=direct\n")
    prompt = launch(status=1)
    for message in (prompt, launch("y\n", mode="direct"), launch(mode="direct")):
        assert all(
            word in message
            for word in ("history rewrites", "any branch", "server", "bypass protection")
        )
    assert "push.example.com" in prompt and "cannot be saved" not in prompt
    (root / ".git-credentials").write_text("https://user:SENSITIVE@push.example.com\n")
    env["SSH_AUTH_SOCK"] = str(root / "another-agent")
    launch(mode="direct")
    assert matches_launch()

    # A non-program connection setting still changes both approvals.
    git("config", "http.extraHeader", "Authorization: Bearer SENSITIVE")
    assert not matches_launch()
    assert "GIT_RELAY_PROJECT_CONFIG=true" in launch(status=1)
    prompt = launch("y\ny\n", mode="direct")
    assert prompt.count("Allow this host access?") == 2
    launch(mode="direct")
    assert matches_launch()

    # Fetch-only changes still invalidate the active launch checksum, but
    # do not change approval of an unchanged, explicit push destination.
    for fetch in (
        "helper::SENSITIVE",
        "helper-alias:repo",
        "https://user:SENSITIVE@fetch.example.com/repo",
    ):
        git("remote", "set-url", "origin", fetch)
        assert not matches_launch()
        launch(mode="direct")
    git("remote", "set-url", "origin", "https://fetch.example.com/repo")

    # Real setup, program and push grants must all expire on each teardown.
    config.write_text(config.read_text() + "SETUP_INPUT_SCRIPT=provide\nHOME_SETUP_SCRIPT=setup\n")
    launch("y\n", mode="direct")
    for command in ("reset", "--clean"):
        launch(mode="direct")
        subprocess.run([cli, command], cwd=project, env=env, input=b"yes\n", check=True)
        assert not list(grants.glob(f"{project_id}-*"))
        assert launch("y\ny\ny\n", mode="direct").count("Allow this host access?") == 3
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\nGIT_RELAY=direct\n")

    # Without the separate push URL, the very same rewrite now supplies
    # a sensitive push destination. Only push approval must repeat.
    before = {p.name: p.read_bytes() for p in grants.iterdir()}
    assert all(f"{project_id}-{name}" in before for name in ("direct", "programs"))
    assert all(b"SENSITIVE" not in value for value in before.values())
    git("config", "--unset-all", "remote.origin.pushurl")
    for _ in range(2):
        prompt = launch("y\n", mode="direct")
        assert prompt.count("Allow this host access?") == 1
        assert "cannot be saved" in prompt and "example.com" in prompt
        assert matches_launch()
        assert before == {p.name: p.read_bytes() for p in grants.iterdir()}


for mask in (0o022, 0o002):
    os.umask(mask)
    with tempfile.TemporaryDirectory() as directory:
        exercise(Path(directory).resolve())
print("PASS: launch permissions, private grants, safe push descriptions and summaries")
