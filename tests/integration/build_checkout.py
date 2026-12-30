"""Install from source with real Podman, then reuse the receipt offline."""

import os
from pathlib import Path
import shutil
import subprocess
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]


def checkout(target):
    # The source bootstrap owns its input list, including its exclusions.
    data = subprocess.check_output(
        ["bash", "-c", 'source scripts/build-programs.sh && build_inputs "$PWD"'], cwd=ROOT
    )
    for raw in data.removesuffix(b"\0").split(b"\0"):
        path = Path(os.fsdecode(raw))
        (target / path).parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(ROOT / path, target / path, follow_symlinks=False)
    for name in ("README.md", "LICENSE", "install.sh"):
        shutil.copy2(ROOT / name, target / name)
    shutil.copytree(ROOT / "docs", target / "docs", symlinks=True)


def install(root):
    source = root / "checkout"
    checkout(source)
    tools = root / "tools"
    tools.mkdir()
    target = root / "install/jailbox"
    bin_dir = root / "bin"
    env = dict(
        os.environ,
        JAILBOX_INSTALL_DIR=str(target),
        JAILBOX_BIN_DIR=str(bin_dir),
        PATH=f"{tools}:{os.environ['PATH']}",
    )
    calls = root / "unexpected"
    env["UNEXPECTED_TOOL_LOG"] = str(calls)

    def block(tool):
        path = tools / tool
        path.write_text('#!/bin/sh\necho "$0" >> "$UNEXPECTED_TOOL_LOG"\nexit 42\n')
        path.chmod(0o755)

    def run_install():
        output = subprocess.check_output(["bash", source / "install.sh"], env=env, text=True)
        assert not calls.exists(), calls.read_text()
        assert (
            subprocess.check_output([bin_dir / "jailbox", "--version"], env=env, text=True).strip()
            == "jailbox dev"
        )
        return output

    for tool in ("go", "python", "python3"):
        block(tool)
    print(run_install())
    assert {p.name for p in target.iterdir()} == {
        "jailbox",
        "jailcore",
        "install.sh",
        "LICENSE",
        "README.md",
        "docs",
        ".jailbox-install",
    }
    assert (bin_dir / "git-remote-jailbox").is_symlink()
    assert (source / "bin/.build-fingerprint").is_file()
    assert not (target / ".build-fingerprint").exists()
    block("podman")
    assert "Checkout programs are up to date." in run_install()


if __name__ == "__main__":
    with TemporaryDirectory(prefix="jailbox-build-checkout.") as directory:
        install(Path(directory).resolve())
