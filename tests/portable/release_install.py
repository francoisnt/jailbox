"""Exercise an already validated platform archive with the native system tools."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile


sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from cli_fixture import committed_project
from distribution import installation, unpack


def uninstall(root, env):
    target = Path(env["JAILBOX_INSTALL_DIR"])
    subprocess.run(["/bin/bash", target / "install.sh", "--uninstall"], env=env, check=True)
    assert not os.path.lexists(target)
    for name in ("jailbox", "jailcore", "git-remote-jailbox"):
        assert not os.path.lexists(root / "bin" / name)


def verify(dist, version, platform):
    with tempfile.TemporaryDirectory() as directory:
        root = Path(directory).resolve()
        unpack(dist / f"jailbox-{version}-{platform}.tar.gz", root)
        env = installation(root)
        home = root / "home"
        home.mkdir()
        project = root / "project"
        project.mkdir()
        committed_project(project)
        env.update(HOME=str(home), XDG_STATE_HOME=str(root / "state"))
        if sys.platform == "darwin":
            env["PATH"] = "/usr/bin:/bin:/usr/sbin:/sbin"
        else:
            tools = root / "tools"
            tools.mkdir()
            for tool in "basename cat chmod cp dirname find git ln mkdir mktemp mv readlink rm ssh uname".split():
                (tools / tool).symlink_to(shutil.which(tool))
            (tools / "sort").symlink_to(shutil.which("false"))
            env["PATH"] = str(tools)
        install = ["/bin/bash", root / f"jailbox-{version}/install.sh"]
        target = root / "share/jailbox"
        subprocess.run(install, env=env, check=True)
        leftover = target / "previous"
        leftover.touch()
        subprocess.run(install, env=env, check=True)
        assert not leftover.exists()
        # Model the managed v0.5.2 installation with its single command link.
        uninstall(root, env)
        target.mkdir(parents=True)
        (target / ".jailbox-install").write_text("jailbox\n")
        (target / "jailbox").write_text("old launcher\n")
        (root / "bin/jailbox").symlink_to(target / "jailbox")
        previous = target / "host"
        previous.mkdir()
        (previous / "old.sh").touch()
        subprocess.run(install, env=env, check=True)
        assert not previous.exists()
        subprocess.run(
            [root / "bin/jailcore", "validate"],
            cwd=project,
            env=dict(env, JAILBOX_CONFIG_DEV_IMAGE="example.invalid/dev"),
            check=True,
        )
        stamp = version.removeprefix("v")
        for name in ("jailbox", "jailcore"):
            assert (
                subprocess.check_output(
                    [root / "bin" / name, "--version"], env=env, text=True
                ).strip()
                == f"jailbox {stamp}"
            )
        subprocess.run(
            [root / "bin/jailcore", "config-schema"], stdout=subprocess.DEVNULL, env=env, check=True
        )
        core = target / "jailcore"
        assert os.readlink(root / "bin/git-remote-jailbox") == str(core)
        result = subprocess.run(
            [core, "service", stamp, "resource", "ssh-instructions", "/unused", "fixture"],
            env=env,
            capture_output=True,
        )
        assert result.returncode, "release exposes test resource operations"
        assert {p.name for p in target.iterdir()} == {
            "jailbox",
            "jailcore",
            "install.sh",
            "LICENSE",
            "README.md",
            "docs",
            ".jailbox-install",
            "VERSION",
        }
        uninstall(root, env)


if __name__ == "__main__":
    if len(sys.argv) != 4:
        sys.exit(2)
    verify(Path(sys.argv[1]), *sys.argv[2:])
