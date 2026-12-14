#!/usr/bin/env python3
"""Check both launch paths against a public CLI double and real Git settings."""

import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
CLIENT = ROOT / "tests/fixtures/editor-client"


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
    for source, name in (("editor.sh", "code"), ("core.sh", "core")):
        shutil.copyfile(CLIENT / source, root / name)
        (root / name).chmod(0o700)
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

    def core(*args, data=None):
        return subprocess.check_output(
            [ROOT / "src/libexec/jailbox-core", "dev", *args], cwd=project, env=env, input=data
        ).strip()

    # Compare the checksum sent to up with core's independent inspection.
    # Keep the same approved request while replacing one input at a time.
    def matches_launch(
        provider="", recipient="", policy="", mode="hold", programs="false", allow=""
    ):
        entries = Path(f"{trace}.up.env").read_bytes().split(b"\0")
        (approved,) = [v for v in entries if v.startswith(b"_JAILBOX_LAUNCH_CHECK=")]
        digest = scope = b""
        if policy:
            frame = core("capture", project, policy)
            digest = core("hash", data=frame + b"\n")
        if mode == "direct" or programs == "true":
            scope = core("git-scope", project, shutil.which("git"), programs, mode, "")
        current = core(
            "launch-inputs",
            project,
            provider,
            recipient,
            "",
            "",
            policy,
            digest,
            scope,
            mode,
            programs,
            allow,
        )
        return approved.split(b"=", 1)[1] == current

    def launch(answer="", *, status=0, editor=False, mode="off", filtered=False):
        trace.write_text("")
        proxy = "http://10.0.0.2:8888" if filtered else ""
        records.write_bytes(
            f"ssh_config\t/test/config\0ssh_host\ttest\0remote_path\t/project\0project_id\t{project_id}\0proxy_url\t{proxy}\0git_relay\t{mode}\0ephemeral_home\ttrue\0".encode()
        )
        result = subprocess.run(
            [
                "bash",
                "-euc",
                'source "$1/file-policy.sh"; source "$1/editor.sh"; warn_low_inotify_watch_limit(){ :; }; launch_file "$2" "$3" "" "$4"',
                "test",
                ROOT / "src/host/frontend",
                root / "core",
                alias,
                "editor" if editor else "headless",
            ],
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

    helper = ROOT / "src/libexec/jailbox-review"
    args = [
        "permissions",
        f"--project={project}",
        "--provider=",
        "--recipient=",
        "--policy=",
        "--relay=off",
        "--project-config=false",
        "--allow=",
    ]
    for invalid, diagnostic in (
        (["permissions"], "requires exactly"),
        (args[:-1], "requires exactly"),
        (args + ["--allow="], "requires exactly"),
        (args[:-1] + ["--policy="], "requires exactly"),
        (args[:-3] + ["--relay=invalid", *args[-2:]], "invalid GIT_RELAY"),
        (args[:-2] + ["--project-config=1", "--allow="], "invalid GIT_RELAY_PROJECT_CONFIG"),
        (args[:-1] + ["--allow=SENSITIVE"], "invalid GIT_RELAY_ALLOW"),
        (["review"], "usage:"),
        (["invalid"], "subcommand"),
    ):
        result = subprocess.run(
            [helper, *invalid], env=env, cwd=project, input="", text=True, capture_output=True
        )
        assert result.returncode and not result.stdout and diagnostic in result.stderr, result
        assert "SENSITIVE" not in result.stderr and not trace.exists()

    for editor in (False, True):
        config.write_text("EDITOR=code\nEGRESS_ALLOW=example.com\n")
        launch(editor=editor, filtered=True)
        env["FAKE_UP_STATUS"] = "43"
        launch(status=43, editor=editor)
        del env["FAKE_UP_STATUS"]
        config.write_text("EDITOR=code\nHOST_COMMAND_POLICY=rules\n")
        (project / "rules").write_text(f"[hostname]\n# {editor}\nallow\n")
        launch("\n", status=1, editor=editor)
        prompt = launch("yes\n", editor=editor)
        assert "HOST_COMMAND_POLICY" in prompt and "allow hostname without arguments" in prompt
        launch(editor=editor)
        assert matches_launch(policy="rules")
        (project / "rules").write_text("[hostname]\ndeny\n")
        assert not matches_launch(policy="rules")
        (project / "rules").write_text(f"[hostname]\n# {editor}\nallow\n")
    # A second checkout with identical policy bytes has its own grants.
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

    # Only allowed commands appear. Values, comments and terminal controls stay private.
    (project / "rules").write_text(
        "# SENSITIVE\n[settings-only]\nlog all\n['notify-send' SENSITIVE]\n"
        "insert 'SENSITIVE\x1b[2J'\nallow \\\n  {{.*}}\n[hostname]\n" + "allow\n" * 2
    )
    prompt = launch(status=1)
    assert "allow notify-send with 2 arguments (1 literal, 1 pattern)" in prompt
    assert "settings-only" not in prompt and "\x1b" not in prompt and "hidden" in prompt
    assert prompt.count("allow hostname without arguments") == 2
    (project / "rules").write_text("[hostname]\n" + "allow\n" * 23)
    prompt = launch(status=1)
    assert prompt.count("allow hostname") == 20 and "3 additional allow rules omitted" in prompt
    (project / "rules").write_text("[hostname]\nSENSITIVE\n")
    assert "invalid HOST_COMMAND_POLICY" in launch(status=1)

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
            assert not matches_launch("provide", name)
        prompt = launch("yes", status=1)
        assert "provide" in prompt and name in prompt
        launch("y\n")
        launch()
        assert matches_launch("provide", name)

    def git(*args):
        subprocess.run(["git", *args], cwd=project, env=env, check=True)

    git("init", "-q", "--template=", "--initial-branch=main")
    git("remote", "add", "origin", "git@example.com:team/repo.git")
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\n")
    for command in ("first", "second"):
        git("config", "core.sshCommand", command)
        if command == "second":
            assert not matches_launch(programs="true")
        warning = launch(status=1)
        assert all(
            word in warning
            for word in (
                "GIT_RELAY_PROJECT_CONFIG=true",
                ".git/config",
                "linked worktree",
                "jailbox review",
            )
        )
        launch("y\n", mode="hold")
        launch(mode="hold")
        assert matches_launch(programs="true")
    config.write_text("GIT_RELAY=direct\nGIT_RELAY_ALLOW=tags,delete\n")
    for address in ("git@example.com:team/repo.git", "https://example.com/next.git"):
        git("remote", "set-url", "origin", address)
        if address.startswith("https"):
            assert not matches_launch(mode="direct", allow="tags,delete")
        prompt = launch("n\n", status=1)
        assert "example.com" in prompt and "tags,delete" in prompt
        launch("yes\n", mode="direct")
        env["SSH_AUTH_SOCK"] = str(root / "different-agent")
        launch(mode="direct")
        assert matches_launch(mode="direct", allow="tags,delete")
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
    git("config", "core.sshCommand", "ssh -i ~/.ssh/key")
    git("config", "url.https://user:SENSITIVE@example.com/.insteadOf", "https://fetch.example.com/")
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\n")
    launch("y\n", mode="hold")
    launch(mode="hold")
    assert matches_launch(programs="true")
    config.write_text("GIT_RELAY_PROJECT_CONFIG=true\nGIT_RELAY=direct\n")
    prompt = launch("y\n", mode="direct")
    assert "push.example.com" in prompt and "cannot be saved" not in prompt
    (root / ".git-credentials").write_text("https://user:SENSITIVE@push.example.com\n")
    env["SSH_AUTH_SOCK"] = str(root / "another-agent")
    launch(mode="direct")
    assert matches_launch(mode="direct", programs="true")

    # A non-program connection setting still changes both approvals.
    git("config", "http.extraHeader", "Authorization: Bearer SENSITIVE")
    assert not matches_launch(mode="direct", programs="true")
    assert "GIT_RELAY_PROJECT_CONFIG=true" in launch(status=1)
    prompt = launch("y\ny\n", mode="direct")
    assert prompt.count("Allow this host access?") == 2
    launch(mode="direct")
    assert matches_launch(mode="direct", programs="true")

    # Fetch-only changes still invalidate the active launch checksum, but
    # do not change approval of an unchanged, explicit push destination.
    git("remote", "set-url", "origin", "https://user:SENSITIVE@fetch.example.com/repo")
    assert not matches_launch(mode="direct", programs="true")
    launch(mode="direct")
    git("remote", "set-url", "origin", "https://fetch.example.com/repo")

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
        assert matches_launch(mode="direct", programs="true")
        assert before == {p.name: p.read_bytes() for p in grants.iterdir()}


for mask in (0o022, 0o002):
    os.umask(mask)
    with tempfile.TemporaryDirectory() as directory:
        exercise(Path(directory).resolve())
print("PASS: launch permissions, private grants, safe push descriptions and summaries")
