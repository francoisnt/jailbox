"""Exercise real SSH sessions against disposable local development images."""

from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
from tempfile import TemporaryDirectory

from cli_fixture import committed_project
from project_identity import prefix
from resource_ledger import project_resources

ROOT = Path(__file__).resolve().parents[2]
PROXIES = (
    "HTTP_PROXY HTTPS_PROXY http_proxy https_proxy NO_PROXY no_proxy ALL_PROXY all_proxy".split()
)
GIT_REDIRECTS = (
    "GIT_DIR GIT_WORK_TREE GIT_COMMON_DIR GIT_INDEX_FILE GIT_OBJECT_DIRECTORY GIT_CONFIG".split()
)
PERSONAL = "XDG_CONFIG_HOME XDG_DATA_HOME XDG_STATE_HOME XDG_CACHE_HOME XDG_RUNTIME_DIR".split()
URL = "http://api.ipify.org/"
CURL = "curl -q -sS --max-time 15 -o /dev/null -w '%{remote_ip}:%{remote_port}' " + URL


def run(*args, cwd=None, env=None, data=b"", check=True):
    result = subprocess.run(
        args, cwd=cwd, env=env, input=data, capture_output=True, timeout=900, check=False
    )
    if check and result.returncode:
        sys.stderr.buffer.write(result.stdout[-2500:] + result.stderr[-2500:])
        raise RuntimeError(f"{args[0]} {args[1]} failed with {result.returncode}")
    return result


class Session:
    def __init__(self, project):
        committed_project(project)
        self.project = project
        self.name = prefix(project)
        self.tag = "localhost/" + self.name + "-fixture"
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("JAILBOX_CONFIG_")}
        self.env.update(
            JAILBOX_CONFIG_DEV_IMAGE=self.tag,
            JAILBOX_CONFIG_PROTECTION_ANCHORS="",
            TOOL="host",
            HOST_ONLY="private",
        )
        self.client = dict(self.env, **dict.fromkeys(PROXIES, "http://127.0.0.1:1"))

    def build(self, recipe):
        (self.project / "Containerfile").write_text(recipe)
        run("podman", "build", "--format=docker", "-t", self.tag, self.project)

    def core(self, *args, **kwargs):
        return run(ROOT / "bin/jailcore", *args, cwd=self.project, env=self.env, **kwargs)

    def up(self):
        result = self.core("up")
        records = self.core("connection-info").stdout.rstrip(b"\0").split(b"\0")
        self.info = dict(r.decode().split("\t", 1) for r in records)
        assert self.info["ssh_host"] == self.name
        return result

    def ssh(self, *command, **kwargs):
        return run(
            "ssh",
            "-T" if command else "-tt",
            "-F",
            self.info["ssh_config"],
            "-o",
            "SendEnv=*PROXY *proxy TOOL HOST_ONLY",
            self.name,
            *command,
            env=self.client,
            **kwargs,
        )

    def script(self, script):
        return self.ssh("sh -eu", data=script.encode()).stdout


@contextmanager
def session():
    with TemporaryDirectory(dir="/tmp", prefix="jailbox-e2e-image-") as directory:
        case = Session(Path(directory).resolve())
        for kind, name in [*project_resources(case.project), ("image", case.tag)]:
            if run("podman", kind, "exists", name, check=False).returncode != 1:
                raise RuntimeError(f"cannot establish absence of {kind} {name}")
        try:
            yield case
        finally:
            cleanup = case.core("--clean", check=False)
            if cleanup.returncode:
                sys.stderr.buffer.write(cleanup.stderr)
                print(f"cleanup failed for {case.name}", file=sys.stderr)
                if sys.exc_info()[0] is None:
                    cleanup.check_returncode()
            else:
                run("podman", "image", "rm", "--ignore", case.tag)


def environment(data):
    return dict(item.split("=", 1) for item in data.decode().rstrip("\0").split("\0"))


def check_session(env):
    for key in (
        PERSONAL
        + GIT_REDIRECTS
        + [
            "SSH_FAKE",
            "JAILBOX_FAKE",
            "HOST_ONLY",
            "BUILD_ONLY",
            "JAILBOX_RUNTIME_VERSION",
            "JAILBOX_SSH_PROXY_URL",
            "container",
        ]
    ):
        assert key not in env, key
    for key, value in {
        "HOME": "/home/jailbox",
        "USER": "jailbox",
        "LOGNAME": "jailbox",
        "SHELL": "/bin/bash",
        "TOOL": "first",
        "PARENT": "shared",
        "EMPTY": "",
        "GIT_EDITOR": "image editor",
        "GIT_MARKER": "yes",
        "XDG_CONFIG_DIRS": "/etc/xdg",
        "XDG_DATA_DIRS": "/usr/share",
        "LITERAL": "one $(touch /tmp/injected) ; # AllowUsers root",
    }.items():
        assert env.get(key) == value, key
    assert all(env.get(key) != "private" for key in ["HOSTNAME", "TERM", "PWD", "SSH_CONNECTION"])


def inspect(kind, name):
    row = json.loads(run("podman", kind, "inspect", name).stdout)[0]
    # Podman can expose Docker health metadata outside the OCI config.
    config = row["Config"]
    for source in (config, row):
        for key in ("Healthcheck", "HealthCheck", "healthcheck"):
            if source.get(key):
                config["Healthcheck"] = source[key]
                return config
    return config


def exchange(case):
    portal = Path(os.fsdecode(case.core("portal").stdout.removesuffix(b"\n")))
    incoming = portal / "input"
    incoming.write_bytes(b"host")
    incoming.chmod(0o600)
    case.script("""test ! -e /portal/image-only
test "$(cat /portal/input)" = host
printf edited >> /portal/input
umask 077
printf sandbox > /portal/output
""")
    outgoing = portal / "output"
    assert incoming.read_bytes() == b"hostedited"
    assert outgoing.stat().st_uid == os.getuid() and outgoing.read_bytes() == b"sandbox"
    outgoing.write_bytes(b"edited")
    case.script('test "$(cat /portal/output)" = edited && rm /portal/input')
    assert not incoming.exists()
    outgoing.unlink()


def inheritance(case):
    ignored = " ".join(key + "=/etc" for key in PERSONAL + GIT_REDIRECTS)
    case.build(f"""FROM localhost/jailbox-test-debian AS parent
ENV TOOL=parent PARENT=shared
FROM parent
ARG BUILD_ONLY=secret
RUN useradd -D -b /srv && mkdir /portal && touch /portal/image-only
RUN mkdir -p /home/jailbox/go && echo original > /home/jailbox/go/seed && chmod 755 /home/jailbox/go && chmod 644 /home/jailbox/go/seed
RUN mkdir -p /opt/first /opt/last /locked && chmod 700 /locked && ln -s /bin/true /opt/first/choice && ln -s /bin/false /opt/last/choice && echo 'export PATH=/usr/bin:/bin OTHER=profile' > /etc/profile.d/00-reset.sh
ENV PATH="/opt/first:/opt/last:${{PATH}}" TOOL=first OTHER=image EMPTY="" LITERAL='one $(touch /tmp/injected) ; # AllowUsers root'
ENV HOME=/wrong USER=wrong LOGNAME=wrong SHELL=/wrong HOSTNAME=private TERM=private PWD=private SSH_CONNECTION=private SSH_FAKE=private JAILBOX_FAKE=private
ENV {ignored} XDG_CONFIG_DIRS=/etc/xdg XDG_DATA_DIRS=/usr/share
ENV GIT_EDITOR="image editor" GIT_MARKER=yes GIT_AUTHOR_NAME=Author GIT_AUTHOR_EMAIL=a@example.invalid GIT_COMMITTER_NAME=Committer GIT_COMMITTER_EMAIL=c@example.invalid
USER nobody
WORKDIR /locked
VOLUME /incidental
HEALTHCHECK CMD exit 24
STOPSIGNAL SIGUSR1
ENTRYPOINT ["/bin/false"]
CMD ["exit","25"]
""")
    base = inspect("image", case.tag)
    assert base["WorkingDir"] == "/locked" and "/incidental" in base["Volumes"]
    assert base["Healthcheck"]["Test"][-1] == "exit 24" and str(base["StopSignal"]) in (
        "SIGUSR1",
        "10",
    )
    assert base["Entrypoint"] == ["/bin/false"]
    case.up()
    live = inspect("container", case.name)
    assert live["WorkingDir"] == "/" and str(live["StopSignal"]) in ("15", "SIGTERM")
    assert (live.get("Healthcheck") or {}).get("Test") in (None, [], ["NONE"])
    mounts = json.loads(run("podman", "inspect", case.name).stdout)[0]["Mounts"]
    assert {m["Destination"] for m in mounts} == {
        "/portal",
        "/home/jailbox",
        "/home/jailbox/project",
        "/run/jailbox",
        "/run/jailbox-sshd",
    }
    exchange(case)
    plain = environment(case.ssh("env -0").stdout)
    check_session(plain)
    assert all(name not in plain for name in PROXIES)
    check_session(environment(case.core("exec", "env", "-0").stdout))
    login = case.ssh(
        data=b'test "$OTHER" = profile && test "$TOOL" = first && image-shell -c true && choice && echo login-ok\nexit $?\n'
    )
    assert b"login-ok" in login.stdout.splitlines()
    case.core("exec", "sh", "-lc", "image-shell -c true && choice")
    assert not case.info["proxy_url"]
    assert case.ssh(CURL).stdout.endswith(b":80")

    print("New home cache directory", case.ssh('ls -ldn "$HOME/go"').stdout.decode().strip())
    case.script("""test "$(getent passwd jailbox | cut -d: -f6)" = /home/jailbox
test "$(cat "$HOME/go/seed")" = original
test ! -e /tmp/injected
cd /home/jailbox/project
touch writable && test -f writable
test "$OTHER" = image
export XDG_CACHE_HOME=$HOME/cache GIT_EDITOR=personal GIT_MARKER=changed
test "$(printenv XDG_CACHE_HOME GIT_EDITOR GIT_MARKER)" = "$(printf '%s\\n' "$HOME/cache" personal changed)"
git init -q "$HOME/repo"
cd "$HOME/repo"
git config --global user.name Dummy
git config --global user.email dummy@example.invalid
git commit --allow-empty -qm identity
test "$(git log -1 --format='%an %ae %cn %ce')" = "Author a@example.invalid Committer c@example.invalid"
mkdir -p "$HOME/.config/git"
mv "$HOME/.gitconfig" "$HOME/.config/git/config"
git config --file "$HOME/.config/git/config" user.name Retained
echo 'user-agent = retained-tool' > "$HOME/.curlrc"
""")
    assert not (case.project / "writable").exists()
    case.build("""FROM localhost/jailbox-test-debian
RUN mkdir -p /home/jailbox/go && echo replacement > /home/jailbox/go/seed
ENV TOOL=second XDG_CONFIG_HOME=/etc PATH="/usr/bin:/bin:/usr/sbin:/sbin:." bad-name=private-omission
""")
    for resume in (False, True):
        if resume:
            run("podman", "stop", case.name)
        case.up()
        assert case.ssh("printenv TOOL").stdout == b"first\n"
    case.core("stop")
    result = case.up()
    assert b"bad-name" in result.stderr and b"SSH PATH" in result.stderr
    assert (
        b"private-omission" not in result.stderr + result.stdout
        and b"XDG_CONFIG_HOME" not in result.stderr
    )
    for resume in (False, True):
        if resume:
            run("podman", "stop", case.name)
        assert case.up().stderr.count(b"bad-name") == 1
    case.script("""test "$TOOL" = second
test "$(cat "$HOME/go/seed")" = original
test ! -e "$HOME/.gitconfig"
test "$(git config --global user.name)" = Retained
git config --global user.email retained@example.invalid
test "$(git config --file "$HOME/.config/git/config" user.email)" = retained@example.invalid
curl -v --max-time 15 http://api.ipify.org/ 2>&1 | grep -i 'User-Agent: retained-tool'
case "$PATH" in *:.) exit 1;; esac
""")


def startup(case):
    case.build("""FROM localhost/jailbox-test-debian
RUN echo 'export STARTS=$((${STARTS:-0}+1))' > /etc/skel/.bashrc
RUN printf 'echo startup-marker; cat >/dev/null\\n' >/startup && printf '[user]\\n name = Fixed\\n' > /etc/image-git
ENV SHLVL=1 BASH_ENV=/startup ENV=/startup GIT_CONFIG_GLOBAL=/etc/image-git TOOL=setup
""")
    for key, name, body in [
        (
            "HOME_SETUP_SCRIPT",
            "setup",
            """test "$STARTS" = 1
test "$BASH_ENV:$ENV:$TOOL" = /startup:/startup:setup
cat > "$HOME/received"
echo setup-complete""",
        ),
        ("SETUP_INPUT_SCRIPT", "provider", r"printf 'first\nnext\000\377\n'"),
    ]:
        path = case.project / name
        path.write_text("#!/bin/sh\nset -eu\n" + body + "\n")
        path.chmod(0o755)
        case.env["JAILBOX_CONFIG_" + key] = name
    case.env["JAILBOX_CONFIG_EPHEMERAL_HOME"] = "true"
    result = case.up()
    exchange(case)
    assert b"SHLVL" not in result.stderr
    assert (
        b"startup-marker" not in result.stdout + result.stderr
        and b"setup-complete" in result.stdout
    )
    assert case.ssh("printenv STARTS").stdout == b"1\n"
    assert case.core("exec", "printenv", "STARTS").stdout == b"1\n"
    payload = b"first\nnext\0\xff\n"
    assert case.core("exec", "cat", "/home/jailbox/received").stdout == payload
    received = case.core("exec", "cat", data=payload)
    assert received.stdout == payload and not received.stderr
    assert case.core("exec", "printenv", "BASH_ENV", "ENV").stdout == b"/startup\n/startup\n"
    case.script("""cd /home/jailbox/project
printf '#!/bin/bash\\necho requested\\n' > requested
chmod +x requested""")
    assert case.core("exec", "./requested").stdout == b"startup-marker\nrequested\n"
    case.core(
        "exec",
        "sh",
        "-ec",
        """if git config --global user.name Personal; then exit 1; fi
unset GIT_CONFIG_GLOBAL
git config --global user.name Personal
test "$(git config --global user.name)" = Personal
test "$(git config --file /etc/image-git user.name)" = Fixed""",
    )


def proxy(case):
    values = {
        name: ("bypass.invalid" if name.lower() == "no_proxy" else "http://127.0.0.1:8765")
        for name in PROXIES
    }
    case.build(
        """FROM localhost/jailbox-test-debian
RUN apt-get update && apt-get install -y python3 && echo 'Acquire::http::Proxy "DIRECT";' > /etc/apt/apt.conf.d/99direct
ENV """
        + " ".join(f"{k}={v}" for k, v in values.items())
        + "\n"
    )
    for filtered in (True, False):
        if filtered:
            case.env["JAILBOX_CONFIG_EGRESS_ALLOW_0"] = "api.ipify.org"
        else:
            del case.env["JAILBOX_CONFIG_EGRESS_ALLOW_0"]
        case.up()
        url = case.info["proxy_url"]
        assert bool(url) == filtered
        env = environment(case.ssh("env -0").stdout)
        for key, value in values.items():
            if filtered:
                value = {"no_proxy": "localhost,127.0.0.1", "all_proxy": ""}.get(key.lower(), url)
            assert env.get(key) == value, key
        nested = environment(
            case.ssh("""shell=$(getent passwd jailbox | cut -d: -f7)
PATH=/venv/bin:$PATH TOOLCHAIN_ROOT=personal "$shell" -lc 'env -0'""").stdout
        )
        assert "/venv/bin" in nested["PATH"].split(":")
        assert nested["TOOLCHAIN_ROOT"] == "personal"
        assert all(nested[key] == env[key] for key in PROXIES)
        run(
            "podman",
            "exec",
            "-d",
            case.name,
            "python3",
            "-m",
            "http.server",
            "8765",
            "--bind",
            "127.0.0.1",
        )
        peer = case.ssh(
            CURL.replace("curl -q", "curl -q --retry 4 --retry-connrefused")
        ).stdout.decode()
        assert peer == (url.removeprefix("http://") if filtered else "127.0.0.1:8765"), peer
        case.core("stop")


def repository_go(case):
    case.build((ROOT / "Containerfile").read_text())
    case.up()
    case.script("""test "$(command -v go)" = /usr/local/go/bin/go
test "$(command -v gofmt)" = /usr/local/go/bin/gofmt
test "$(go env GOTOOLCHAIN CGO_ENABLED)" = "$(printf 'local\\n0')"
""")


def go_workflow(case, guide):
    if guide:
        text = (ROOT / "docs/image-compatibility.md").read_text()
        recipe = text.split("```dockerfile\n", 1)[1].split("```", 1)[0]
        setting = text.split("```ini\n", 1)[1].split("```", 1)[0].strip()
        assert setting == "DEV_TARGET_STAGE=dev"
        (case.project / "Containerfile").write_text(recipe)
        del case.env["JAILBOX_CONFIG_DEV_IMAGE"]
        case.env["JAILBOX_CONFIG_DEV_TARGET_STAGE"] = "dev"
    else:
        case.env["JAILBOX_CONFIG_DEV_IMAGE"] = "docker.io/library/golang:1.27-trixie"
    case.up()
    # tidy checks the module cache before contacting the checksum service.
    # download can fail earlier while saving checksum state under GOPATH.
    initial = (
        """test "$GOPATH" = "$HOME/go"
"""
        if guide
        else """test "$GOPATH" = /go
test "$(go env GOMODCACHE)" = /go/pkg/mod
if go mod tidy >go-error 2>&1; then
    echo "Unexpected success with read-only Go module cache" >&2
    exit 1
fi
cat go-error >&2
grep -Ei '/go/pkg.*(read-only file system|permission denied)' go-error
export GOPATH="$HOME/go"
go mod download
"""
    )
    case.script(
        """cd /home/jailbox/project
set -x
test ! -e "$HOME/go/pkg/mod"
go version
go env GOPATH GOMODCACHE
echo 'module fixture' > go.mod
echo 'go 1.27' >> go.mod
echo 'require rsc.io/quote v1.5.2' >> go.mod
echo 'package main; import ("fmt"; "rsc.io/quote"); func main(){fmt.Println(quote.Go())}' > main.go
gofmt -w main.go
"""
        + initial
        + """test "$(go env GOMODCACHE)" = "$HOME/go/pkg/mod"
go mod tidy
go build -o example .
./example > result
cat result
grep 'communicate' result
"""
    )


def rust(case):
    case.env["JAILBOX_CONFIG_DEV_IMAGE"] = "docker.io/library/rust:1.90-trixie"
    case.up()
    case.script("""cd /home/jailbox/project
test ! -e "$HOME/.cargo/registry"
test "$CARGO_HOME" = /usr/local/cargo
test "$(command -v cargo)" = /usr/local/cargo/bin/cargo
test "$(command -v rustc)" = /usr/local/cargo/bin/rustc
cargo --version
rustc --version
cargo new --vcs none demo
cd demo
echo 'itoa = "=1.0.15"' >> Cargo.toml
echo 'fn main(){println!("{}",itoa::Buffer::new().format(42));}' > src/main.rs
if cargo fetch 2>cargo-error; then
    echo "Unexpected success with read-only Cargo registry" >&2
    exit 1
fi
cat cargo-error >&2
grep -Ei 'read-only file system|permission denied' cargo-error
export CARGO_HOME="$HOME/.cargo"
cargo fetch
cargo build
test "$(./target/debug/demo)" = 42
""")


if __name__ == "__main__":
    for scenario in (inheritance, startup, proxy, repository_go, rust):
        print("Image session", scenario.__name__, flush=True)
        with session() as machine:
            scenario(machine)
    for example in (False, True):
        print("Go guide example" if example else "Go upstream defaults", flush=True)
        with session() as machine:
            go_workflow(machine, example)
