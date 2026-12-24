"""Real kernel, SSH and wrapper checks, sharing the integration launch."""

from pathlib import Path
import os
import re
import shutil
import subprocess
import tempfile
import time
from uuid import uuid4

from runner_log import ROOT
from stages import cleanup

SANDBOX = ROOT / "tests/lib/sandbox"
HARDENED = ["--cap-drop=ALL", "--security-opt=no-new-privileges"]
READ_ONLY = [
    "--replace",
    "--env",
    "JAILBOX_SSH_PROXY_URL=",
    "--read-only",
    "--tmpfs",
    "/tmp:rw,size=64m",
    *HARDENED,
]


def wrapper(test, *args):
    return [os.environ["WRAPPER_TESTS"], "-test.run", f"^TestWrapper{test}$", "--", *args]


def restart(ctr, config):
    port = re.search(r"(?m)^\s*Port (\d+)", config.read_text())[1]
    for attempt in range(10):
        result = subprocess.run(["podman", "start", ctr], capture_output=True, text=True)
        if result.returncode == 0:
            return
        output = result.stdout + result.stderr
        if (
            attempt == 9
            or "pasta failed" not in output
            or f"Failed to bind port {port} (Address already in use)" not in output
        ):
            raise RuntimeError(
                f"could not restart fixture '{ctr}' on port {port}\n{output}\nCheck for a lingering listener or overlapping test run."
            )
        time.sleep(1)


def lanes(stage, image, uid):
    # Keep the files and image if a dependent removal fails.
    # A temporary directory suffix can end in "_", invalid before the image's "-dev".
    name = f"jailbox-writable-{uuid4().hex}"
    root = Path(tempfile.mkdtemp())
    project = root / "project"
    transport = root / "transport"
    lane = project / "lane"
    protected = lane / "protected"
    generated = protected / "generated"
    hidden = generated / "restricted/output/hidden"
    try:
        hidden.mkdir(parents=True)
        (lane / "hidden/child").mkdir(parents=True)
        stage.run("git", "-C", project, "init", "-q")
        (project / ".git/hooks").mkdir(exist_ok=True)
        (project / ".git/info").mkdir(exist_ok=True)
        with (project / ".git/info/exclude").open("a") as f:
            print(
                "/lane/Containerfile\n/lane/hidden/\n/lane/protected/generated/restricted/output/hidden/",
                file=f,
            )
        for folder in (project, *lane.rglob("*"), lane, project / ".git/hooks"):
            folder.chmod(0o755)
        (project / ".git/config").chmod(0o644)
        for path, text in [
            (project / "single", "original"),
            (lane / "policy", "protected"),
            (lane / "hidden/.secret", "secret"),
            (hidden / "data", "secret"),
            *(
                (folder / "Containerfile", f"FROM {image}\n")
                for folder in (lane, lane / "hidden", generated)
            ),
        ]:
            path.write_text(text)
            path.chmod(0o644)
        for path, target in [
            (protected / "link", "generated"),
            (generated / "readonly-link", ".."),
            (generated / "hidden-link", "restricted/output/hidden"),
            (protected / "broken", "missing"),
            (protected / "cycle", "cycle"),
            (protected / "project-root", "../.."),
        ]:
            path.symlink_to(target)
        transport.mkdir()
        ssh = transport / "ssh"
        shutil.copy(ROOT / "tests/fixtures/mount-ssh.py", ssh)
        ssh.chmod(0o700)
        env = dict(os.environ, PATH=f"{transport}:{os.environ['PATH']}", RUNTIME_MOUNT_PROBE=name)

        def launch(shape, policy):
            stage.run(*wrapper("Lanes", project, name, uid, shape, policy), env=env)

        def probe(script, *args):
            stage.run(
                "podman",
                "exec",
                "-i",
                name,
                "bash",
                "-s",
                *args,
                input=(SANDBOX / f"check-{script}.sh").read_bytes(),
            )

        def remove():
            stage.run("podman", "rm", "-f", "--time", "0", name)

        launch("alternating", "writable")
        probe("writable-paths")
        stage.check(True, "writable lanes, regular files, nested protection and Git commits")
        probe("path-policy")
        assert (lane / "Containerfile").read_bytes() == (generated / "Containerfile").read_bytes()
        assert (hidden / "data").read_text() == "secret"
        remove()
        stage.check(True, "alternating exceptions preserve automatic files and hidden contents")
        for shape, mask in (("exact", "lane/Containerfile"), ("ancestor", "lane/hidden")):
            source = project / mask if shape == "exact" else project / mask / "Containerfile"
            link = project / "hardlink"
            link.unlink(missing_ok=True)
            os.link(source, link)
            copy = project / "copy"
            shutil.copy(source, copy)
            expected = source.read_bytes()
            for policy in ("writable", "readonly"):
                launch(shape, policy)
                mounts = stage.run(
                    "podman",
                    "container",
                    "inspect",
                    name,
                    "--format",
                    "{{range .Mounts}}{{println .Destination}}{{end}}",
                )
                if any(
                    Path(dest).is_relative_to("/project/" + mask) for dest in mounts.splitlines()
                ):
                    raise AssertionError("hidden policy emitted a re-exposing overlay")
                try:
                    probe("hidden-paths", "--", shape, policy, project)
                except subprocess.CalledProcessError as exc:
                    raise AssertionError(f"hidden {shape} under {policy} parent") from exc
                assert source.read_bytes() == expected and link.read_bytes() == copy.read_bytes()
                assert (lane / "hidden/.secret").read_text() == "secret" and (
                    lane / "hidden/child"
                ).is_dir()
                remove()
                stage.check(True, f"native {shape} mask under {policy} parent")
    finally:
        with cleanup():
            stage.run("podman", "rm", "-f", "--time", "0", "--ignore", name)
            stage.run("podman", "image", "rm", "--ignore", name + "-dev")
            shutil.rmtree(root)


def bad_runtime(stage, image, ssh, ctr, root):
    ctr += "-bad-runtime"
    runtime = root / "bad-runtime"
    home = root / "bad-home"
    runtime.mkdir()
    home.mkdir()
    uid = os.getuid() + 10000
    stage.run("ssh-keygen", "-t", "ed25519", "-f", runtime / "ssh_host_ed25519_key", "-N", "", "-q")
    shutil.copy(ssh / "key.pub", runtime / "authorized_keys")
    (runtime / "authorized_keys").chmod(0o600)
    try:
        result = subprocess.run(
            [
                "podman",
                "run",
                "-d",
                "--name",
                ctr,
                *READ_ONLY,
                "--userns=keep-id",
                "--env",
                "LD_PRELOAD=/missing-jailbox-startup-marker.so",
                "--user",
                f"{uid}:{uid}",
                "--tmpfs",
                "/run:rw,size=64m",
                "-v",
                f"{home}:/home/jailbox:Z",
                "-v",
                f"{runtime}:/run/jailbox-sshd:ro,Z",
                image,
            ]
        )
        status = result.returncode
        if not status:
            stage.run("podman", "wait", ctr, timeout=60)
            status = int(stage.run("podman", "inspect", ctr, "--format", "{{.State.ExitCode}}"))
        logs = subprocess.check_output(["podman", "logs", ctr], stderr=subprocess.STDOUT, text=True)
        if not stage.check(
            status != 0
            and "missing-jailbox-startup-marker" not in logs
            and "sshd runtime directory" in logs,
            "bad sshd runtime directory fails before sshd",
        ):
            print(logs)
    finally:
        stage.run("podman", "rm", "-f", "--ignore", ctr)


def wait(ssh, *, mismatch=False):
    for _ in range(30):
        result = subprocess.run(
            [*ssh, "true"], capture_output=True, env=dict(os.environ, LC_ALL="C")
        )
        if not result.returncode:
            if mismatch:
                raise AssertionError("wrong live server key accepted")
            return
        if mismatch and b"REMOTE HOST IDENTIFICATION HAS CHANGED" in result.stderr:
            return
        time.sleep(1)
    raise RuntimeError(result.stderr)


def generation(stage, ctr, config, ssh):
    directory = config.parent
    server = directory / "server"

    def snapshot():
        return {
            path: path.read_bytes()
            for path in [*server.iterdir(), directory / "key", directory / "known_hosts", config]
        }

    def stop():
        stage.run("podman", "stop", ctr)

    before = snapshot()
    stop()
    restart(ctr, config)
    wait(ssh)
    stage.check(before == snapshot(), "restart preserves authentication and configuration bytes")
    stop()
    key = server / "ssh_host_ed25519_key"
    public = key.with_suffix(".pub")
    for path in (key, public):
        path.rename(directory / path.name)
    stage.run("ssh-keygen", "-t", "ed25519", "-f", key, "-N", "", "-q")
    public.chmod(0o644)
    restart(ctr, config)
    wait(ssh, mismatch=True)
    stop()
    for path in (key, public):
        (directory / path.name).replace(path)
    restart(ctr, config)
    wait(ssh)
    stage.check(True, "SSH rejects changed key and accepts restored key")
    stop()
    key.chmod(0o644)
    restart(ctr, config)
    stage.run("podman", "wait", ctr, timeout=60)
    status = int(stage.run("podman", "inspect", ctr, "--format", "{{.State.ExitCode}}"))
    stage.check(
        status != 0 and key.stat().st_mode & 0o777 == 0o644,
        "startup refuses exposed key without repairing it",
    )
    key.chmod(0o600)
    restart(ctr, config)
    wait(ssh)


def forwarding(stage, ssh, ctr):
    with tempfile.TemporaryDirectory() as directory:
        socket = Path(directory) / "socket"
        with subprocess.Popen(["ssh-agent", "-D", "-a", socket]) as agent:
            try:
                for _ in range(50):
                    if socket.is_socket() or agent.poll() is not None:
                        break
                    time.sleep(0.1)
                assert agent.poll() is None and socket.is_socket()
                stage.run(
                    "ssh",
                    "-A",
                    *ssh[1:],
                    'test -z "$SSH_AUTH_SOCK"',
                    env=dict(os.environ, SSH_AUTH_SOCK=str(socket)),
                )
                policy = stage.run(
                    "podman", "exec", ctr, "sshd", "-T", "-f", "/etc/ssh/jailbox_sshd_config"
                )
                stage.check(
                    {"allowagentforwarding no", "x11forwarding no"}
                    <= set(policy.lower().splitlines()),
                    "agent and X11 forwarding disabled",
                )
            finally:
                agent.terminate()


def contract(stage, root, ctr, image, dev, port):
    uid = stage.run(
        "podman",
        "run",
        "--rm",
        "--network=none",
        *HARDENED,
        "--read-only",
        "--entrypoint",
        "id",
        image,
        "-u",
        "jailbox",
    )
    assert re.fullmatch("[1-9][0-9]{0,4}", uid)
    lanes(stage, image, uid)
    project = root / "project"
    home = root / "home"
    auth = root / "auth"
    for folder in (project, home, auth):
        folder.mkdir(mode=0o700)
    stage.run("git", "-c", "init.templateDir=", "init", "-q", project)
    (project / ".git/hooks").mkdir(exist_ok=True)
    (project / ".github/workflows").mkdir(parents=True)
    (project / ".github/workflows").chmod(0o755)
    for file in ("Containerfile", "Dockerfile"):
        (project / file).write_text("FROM scratch\n")
        (project / file).chmod(0o644)
    stage.run(*wrapper("Security", dev, auth, str(port), project))
    stage.check(True, "isolated probes, managed SSH keys and immutable rules")
    directory = auth / "ssh-generation"
    bad_runtime(stage, image, directory, ctr, root)
    startup = []
    if stage.name == "debian":
        trap = home / "ssh-keygen"
        trap.write_text("#!/bin/sh\ntouch /home/jailbox/unexpected-tool\nexit 19\n")
        trap.chmod(0o700)
        startup = [
            "--env",
            "TZ=UTC+3",
            "--env",
            "PATH=/home/jailbox:/usr/sbin:/usr/bin:/sbin:/bin",
            "--env",
            "BASH_ENV=/home/jailbox/ssh-keygen",
        ]
    stage.run(
        "podman",
        "run",
        "-d",
        "--name",
        ctr,
        *READ_ONLY,
        f"--userns=keep-id:uid={uid},gid={uid}",
        "--user",
        f"{uid}:{uid}",
        *startup,
        "--mount",
        "type=tmpfs,destination=/run,tmpfs-size=64m,tmpfs-mode=0700,U=true",
        "-p",
        f"127.0.0.1:{port}:2222",
        "-v",
        f"{home}:/home/jailbox:Z",
        "-v",
        f"{directory}/server:/run/jailbox-sshd:ro,Z",
        "-v",
        f"{directory}/rules:/run/jailbox:ro,Z",
        "-v",
        f"{project}:/home/jailbox/project:Z",
        "-v",
        f"{project}/Containerfile:/home/jailbox/project/Containerfile:Z,ro",
        "-v",
        f"{project}/.git/hooks:/home/jailbox/project/.git/hooks:Z,ro",
        image,
    )
    stage.check(True, "SSH host key pinned before creation")
    config = directory / "ssh_config"
    ssh = ["ssh", "-F", config, "-o", "ConnectTimeout=3", "jailbox-test"]
    try:
        wait(ssh)
    except RuntimeError:
        subprocess.run(["podman", "logs", ctr])
        raise
    assert not (home / "unexpected-tool").exists()
    stage.check(True, "SSH ready without developer startup overrides")
    generation(stage, ctr, config, ssh)

    def remote(command, expected="", **options):
        actual = stage.run(*ssh, command, **options)
        stage.check(actual == expected, command)

    if stage.name == "debian":
        remote("printenv TZ", "UTC+7")
    remote("whoami", "jailbox")
    remote("id -u", uid)
    if stage.name == "uid-owned-by-other-user":
        remote("id -u " + ("node" if os.getuid() == 1000 else "appuser"), str(os.getuid()))
        remote("id -u node", "1000")
        stage.run(*ssh, "node --version")
        stage.check(uid != str(os.getuid()), "collision selects another UID")
    remote("touch /home/jailbox/project/owner-check")
    owner = (project / "owner-check").stat()
    stage.check((owner.st_uid, owner.st_gid) == (os.getuid(), os.getgid()), "mapped owner")
    stage.run(*ssh, "bash -s", input=(SANDBOX / "check-runtime-dir.sh").read_bytes())
    stage.run(
        *ssh,
        """grep -Fxq 'Git relay: off' /run/jailbox/path-policy.txt &&
        ! chmod u+w /run/jailbox/path-policy.txt 2>/dev/null &&
        keys=$(git -C /home/jailbox/project config --local --name-only --list) &&
        ! printf '%s\\n' "$keys" | grep -q '^hook[.]jailbox-path-permissions'""",
    )
    remote("test -d /home/jailbox")
    reader = """awk '$5 == "/" { count++; split($6, options, ","); print options[1] } END { exit count != 1 }' /proc/self/mountinfo"""
    remote(reader, "ro")
    stage.check(
        stage.run(
            "podman",
            "run",
            "--rm",
            "--network=none",
            *HARDENED,
            "--entrypoint",
            "/bin/sh",
            image,
            "-c",
            reader,
        )
        == "rw",
        "writable root control",
    )
    for path in ("/var/run/docker.sock", "/run/podman/podman.sock"):
        remote("! test -S " + path)
    remote("""awk '/^CapEff:/ {print $2}' /proc/1/status""", "0000000000000000")
    forwarding(stage, ssh, ctr)
    stage.run(*wrapper("Decoys", config, project))
    stage.check(True, "writable decoys detected without mutation")
