#!/usr/bin/env python3
"""Exercise native launch, attachment, and cleanup against the public core protocol."""

import hashlib
import resource
import runpy
import os
from pathlib import Path
import re
import shutil
import sys
import signal
import subprocess
import tempfile
import time

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tests/lib"))
from editor.proof import check_settings
from cli_fixture import committed_project, install_editor_client


def wait_exited(pid):
    """Wait for a child of a stopped process: a zombie on Linux, already gone on macOS."""
    deadline = time.monotonic() + 10
    while True:
        result = subprocess.run(
            ["ps", "-o", "stat=", "-p", str(pid)], capture_output=True, text=True
        )
        assert not result.stderr, result
        state = result.stdout.strip()
        if state.startswith("Z") or (result.returncode == 1 and not state):
            return
        assert result.returncode == 0 and time.monotonic() < deadline, result
        time.sleep(0.01)


def terminal_interrupt(cli, project, env, trace, core_exits_first):
    terminal = runpy.run_path(str(ROOT / "tests/lib/shell_terminal.py"))["Terminal"]
    trace.write_text("")
    output = trace.with_name("interrupt")
    env = env | {
        "FAKE_INTERRUPT": "true",
        "FAKE_CLEANUP_SECONDS": "0" if core_exits_first else "0.5",
    }
    with terminal([cli, "--no-editor"], project, output, env=env) as tty:
        tty.until(b"ready")
        core = int(re.search(rb"core-pid=(\d+)", tty.data)[1])
        # Delay the frontend's copy of Ctrl-C until core is cleaning up or has exited.
        tty.process.send_signal(signal.SIGSTOP)
        os.waitpid(tty.process.pid, os.WUNTRACED)
        tty.send(b"\x03")
        tty.until(b"cleaning")
        if core_exits_first:
            wait_exited(core)
        tty.process.send_signal(signal.SIGCONT)
        tty.finish(expected=130)
        assert b"finished" in tty.data
    assert output.with_suffix(".stderr").read_bytes().count(b"home setup was interrupted") == 1


def exercise(root):
    project = root / "checkout"
    project.mkdir()
    committed_project(project)
    project_id = hashlib.sha256(os.fsencode(project)).hexdigest()[:12]
    config = project / "jailbox.conf"
    runtime = root / "runtime"
    cli = runtime / "jailbox"
    cli.parent.mkdir(parents=True)
    shutil.copy(ROOT / "bin/jailbox", cli)
    core = runtime / "jailcore"
    tools = root / "tools"
    tools.mkdir()
    install_editor_client(core, tools, "code", "codium")
    for name in ("bash", "env", "cat", "sleep"):
        (tools / name).symlink_to(shutil.which(name))
    trace = root / "trace"
    records = root / "records"
    state = root / "state with spaces"
    mode = state / "jailbox/launch-modes" / project_id
    profile = state / "jailbox/editor-profiles" / project_id
    settings = profile / "User/settings.json"
    ssh = '/host/a "quoted"\\ssh config é 😀'
    remote = '/remote/a "quoted"\\project é 😀'
    valid = f"ssh_config\t{ssh}\0ssh_host\ttest\0remote_path\t{remote}\0project_id\t{project_id}\0proxy_url\thttp://10.0.0.2:8888\0git_relay\thold\0ephemeral_home\tfalse\0".encode()
    records.write_bytes(valid + b"future_field\topaque\tvalue\n\xff\0")
    env = dict(
        PATH=str(tools),
        HOME=str(root),
        XDG_STATE_HOME=str(state),
        FAKE_TRACE=str(trace),
        FAKE_RECORDS=str(records),
        EDITOR="invalid",
        JAILBOX_EDITOR="invalid",
        JAILBOX_CONFIG_UNKNOWN="secret",
        _JAILBOX_LAUNCH_CHECK="forged",
    )

    def call(*args, status=0, answer="", **changes):
        trace.write_text("")
        result = subprocess.run(
            [cli, *args],
            cwd=project,
            env=env | changes,
            capture_output=True,
            text=True,
            input=answer,
            timeout=15,
        )
        assert result.returncode == status, (args, result)
        assert "secret" not in result.stderr
        return result.stderr

    def policy(command):
        return [
            v
            for v in Path(f"{trace}.{command}.env").read_bytes().split(b"\0")
            if v.startswith(b"JAILBOX_CONFIG_")
        ]

    for kind in ("directory", "link", "pipe"):
        if kind == "directory":
            config.mkdir()
        elif kind == "link":
            config.symlink_to("missing")
        else:
            os.mkfifo(config, 0o600)
        before = config.lstat()
        assert "refusing to overwrite" in call("init", status=1)
        assert config.lstat() == before and not (project / "Containerfile").exists()
        if kind == "pipe":
            assert "regular file" in call("validate", status=1)
        config.rmdir() if kind == "directory" else config.unlink()
    config.write_text("DEV_IMAGE=example\nEGRESS_ALLOW=example.org\n")
    for versions in ({"FAKE_VERSION": "1.2.3"}, {"FAKE_VERSION_STATUS": "42"}):
        assert "version" in call(status=1, **versions)
        assert not trace.read_text()
    core.rename(tools / "jailcore")
    assert "bundled jailcore" in call(status=1)
    core.symlink_to(tools / "jailcore")
    assert "unsafe" in call(status=1)
    core.unlink()
    (tools / "jailcore").rename(core)
    for args in (
        ("up",),
        ("config-schema",),
        ("connection-info",),
        ("project-check",),
        ("ssh-config",),
        ("review-prepare",),
        ("review-apply",),
    ):
        call(*args, status=2)
    for changes in (
        {"XDG_STATE_HOME": "relative"},
        {"XDG_STATE_HOME": "/bad\nstate"},
        {"HOME": "relative", "FAKE_INVENTORY": "missing"},
        {"FAKE_INVENTORY_STATUS": "42"},
        {"FAKE_INVENTORY": "missing"},
    ):
        assert "resolved editor" in call(status=1, **changes)
        assert (
            trace.read_text().splitlines()[0] == "core:project-check"
            and "core:up" not in trace.read_text()
        )
    diagnostic = call(status=1, HOME="relative", FAKE_INVENTORY="missing")
    assert "profile home must be an absolute" in diagnostic
    assert "missing required extension jeanp413.open-remote-ssh" in diagnostic
    assert (
        trace.read_text().splitlines()[0] == "core:project-check"
        and "core:up" not in trace.read_text()
    )
    call("validate", status=43, FAKE_RESULT="43")
    assert trace.read_text() == "core:validate\n"
    for args in [(), ("--no-editor",)]:
        call(*args, status=41, FAKE_UP_STATUS="41")
        assert trace.read_text().splitlines()[-1] == "core:up"
        call(*args, status=42, FAKE_CONNECTION_STATUS="42")
        assert trace.read_text().splitlines()[-1] == "core:connection-info"
        records.write_bytes(valid + b"partial")
        assert "unterminated" in call(*args, status=1)
        records.write_bytes(valid.replace(project_id.encode(), b"aaaaaaaaaaaa"))
        assert "identity" in call(*args, status=1)
        assert not mode.exists() and not profile.exists()
        records.write_bytes(valid + b"extra\t\xff\0")

    assert "glibc" not in call("--no-editor", EDITOR_LIBC="glibc 2.27 x86_64")
    assert "watcher-check" not in trace.read_text()
    assert mode.read_text() == "headless\n" and not profile.exists()
    # Fail the settings write after creating the profile directory. The other
    # fixture files fit under this limit, including the captured environment.
    records.write_bytes(valid.replace(ssh.encode(), b"/" + b"x" * 16384))
    result = subprocess.run(
        [cli],
        cwd=project,
        env=env,
        capture_output=True,
        timeout=15,
        preexec_fn=lambda: resource.setrlimit(resource.RLIMIT_FSIZE, (8192, 8192)),
    )
    assert result.returncode and b"publish editor settings" in result.stderr, result
    assert not profile.exists() and "launch:" not in trace.read_text()
    records.write_bytes(valid + b"extra\t\xff\0")
    for name in ("codium", "code"):
        if name == "code":
            (tools / "codium").rename(root / "codium")
        assert "could not identify" in call(EDITOR_LIBC="secret\x1b[31m")
        assert trace.read_text().endswith(f"watcher-check\nlaunch:{name}\n")
        assert "could not identify" in call(WATCHER_STATUS="255")
        assert trace.read_text().endswith(f"watcher-check\nlaunch:{name}\n")
        diagnostic = call(status=44, FAKE_EDITOR_STATUS="44", EDITOR_LIBC="glibc 2.27 x86_64")
        assert diagnostic.index("glibc 2.27") < diagnostic.index("Could not open")
        assert f"Could not open {name}" in diagnostic
        assert "sandbox is running" in diagnostic and "jailbox shell" in diagnostic
        assert trace.read_text().splitlines() == [
            "core:project-check",
            f"inventory:{name}",
            "core:up",
            "core:connection-info",
            "watcher-check",
            f"launch:{name}",
        ]
        assert mode.read_text() == name + "\n"
        assert (
            Path(f"{trace}.up.env").read_bytes()
            == Path(f"{trace}.connection-info.env").read_bytes()
        )
        argv = Path(f"{trace}.argv").read_bytes().split(b"\0")
        assert argv == [
            b"--extensions-dir",
            Path(f"{trace}.inventory-dir").read_bytes(),
            b"--user-data-dir",
            os.fsencode(profile),
            b"--remote",
            b"ssh-remote+test",
            remote.encode(),
            b"",
        ]
        (tools / name).rename(root / name)
        for command in ("exec", "shell"):
            call(command, "true") if command == "exec" else call(command)
            assert trace.read_text() == f"core:project-check\ncore:{command}\n"
            assert policy(command) == policy("up")
        (root / name).rename(tools / name)
        if name == "codium":
            check_settings(settings, ssh, root)
            settings.write_text(
                '{// mine\n"custom":{"nested":[1,]}, "http.proxy":"http://personal","remote.autoForwardPorts":true,}'
            )
        else:
            text = settings.read_text()
            assert (
                "// mine" in text
                and '"http.proxy":"http://personal"' in text
                and '"remote.autoForwardPorts":true' in text
                and "readonlyFromPermissions" not in text
            )
    config.write_text("EDITOR=code\nEGRESS_ALLOW=\n")
    call()
    assert "http://personal" in settings.read_text()
    assert b"JAILBOX_CONFIG_EGRESS_ALLOW=" in policy("up")
    for bad in (
        valid + b"project_id\t012345abcdef\0",
        valid.replace(remote.encode(), b"relative"),
        valid.replace(ssh.encode(), b"/host/invalid\xff"),
    ):
        records.write_bytes(bad)
        call(status=1)
        assert "launch:" not in trace.read_text() and "http://personal" in settings.read_text()
    records.write_bytes(valid)
    for version in ("0.0.1", "999.999.999"):
        inventory = f"ms-vscode-remote.remote-ssh\nother.extension@{version}"
        assert version not in call(FAKE_INVENTORY=inventory)
    for fallback in ("", None):
        if fallback is None:
            del env["XDG_STATE_HOME"]
        else:
            env["XDG_STATE_HOME"] = fallback
        call()
        assert (
            root / ".local/state/jailbox/editor-profiles" / project_id / "User/settings.json"
        ).exists()
    env["XDG_STATE_HOME"] = str(state)
    settings.write_text("{broken")
    diagnostic = call("--config", "jailbox.conf", status=1)
    assert "publish editor settings" in diagnostic and str(settings) in diagnostic
    assert "jailbox --config 'jailbox.conf' shell" in diagnostic
    assert "launch:" not in trace.read_text() and settings.read_text() == "{broken"
    settings.write_text("{}")
    call()
    saved = settings.read_bytes()
    assert b"http.proxy" not in saved
    config.write_text("EDITOR=code\nEGRESS_ALLOW=other.org\n")
    call()
    assert settings.read_bytes() == saved
    call("--no-editor")
    assert settings.read_bytes() == saved
    call("exec", "true")
    assert policy("exec") == policy("up")
    (tools / "code").rename(root / "code")
    assert "missing executable code" in call(status=1)
    config.write_text("EDITOR=\n")
    assert "missing binaries" in call(status=1)
    for command in ("stop", "reset", "--clean"):
        mode.unlink()
        mode.mkdir()
        (mode / "keep").touch()
        assert "completed" in call(command, answer="yes\n", status=1)
        prefix = "core:portal\n" if command == "--clean" else ""
        assert trace.read_text() == prefix + f"core:{command}\n"
        (mode / "keep").unlink()
        mode.rmdir()
        call("--no-editor")
    for core_exits_first in (False, True):
        terminal_interrupt(cli, project, env, trace, core_exits_first)
    for sig in (signal.SIGHUP, signal.SIGINT, signal.SIGTERM):
        trace.write_text("")
        with subprocess.Popen(
            [cli, "exec", "sleep"],
            cwd=project,
            env=env | {"FAKE_WAIT": "true"},
            stderr=subprocess.PIPE,
        ) as child:
            try:
                for _ in range(500):
                    if "core:exec" in trace.read_text():
                        break
                    time.sleep(0.01)
                else:
                    raise AssertionError("core did not start")
                child.send_signal(sig)
                assert child.wait(timeout=5) == 128 + sig
            finally:
                if child.poll() is None:
                    child.kill()


for mask in (0o022, 0o002):
    os.umask(mask)
    with tempfile.TemporaryDirectory() as directory:
        exercise(Path(directory).resolve())
