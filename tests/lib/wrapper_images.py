"""Build the shared image inputs, and optionally exercise the runtime contract."""

import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
from runner_log import ROOT
from workspace import base_images
from stages import Pool, directory, run_meta, image_meta, capture, display
from runtime_security import contract, wrapper

POSITIVE = ("debian", "alpine", "fedora")
ALL = (*POSITIVE, "uid-owned-by-other-user", "user-conflict")


def build(stage, mode):
    name = stage.name
    dev = f"jailbox-test-{name}"
    image = f"jailbox-wrapper-{name}"
    ctr = dev + "-ctr"
    log = stage.logs / f"{name}.build.log"
    prepare = mode == "prepare"

    def cleanup():
        if not prepare:
            for op in ("stop", "rm"):
                subprocess.run(["podman", op, ctr], capture_output=True)

    def compile_image(destination, command, conflict=False):
        status = capture(destination, *command)
        if status:
            output = destination.read_text(errors="replace")
            if conflict and re.search(
                "already exists in the dev image|already belongs to existing image user", output
            ):
                stage.check(True, "unsafe user conflict rejected")
                return
            raise RuntimeError("\n".join(output.splitlines()[-20:]))
        if conflict:
            raise AssertionError("managed user conflict accepted")

    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp)
        try:
            cleanup()
            with stage.phase("dev-image-build"):
                args = ["podman", "build", "--target", name]
                if name == "uid-owned-by-other-user":
                    args.extend(["--build-arg", f"HOST_UID={os.getuid()}"])
                pins = base_images()
                for key in POSITIVE:
                    args.extend(["--build-arg", f"BASE_IMAGE_{key.upper()}={pins[key]}"])
                compile_image(
                    log,
                    [
                        *args,
                        "-t",
                        dev,
                        "-f",
                        ROOT / "tests/integration/dev-images.Containerfile",
                        ROOT,
                    ],
                )
                identity = stage.run("podman", "image", "inspect", dev, "--format", "{{.Id}}")
            canonical = ROOT / "src/container"
            context = canonical
            if name == "debian" and not prepare:
                context = shutil.copytree(canonical, root / "context", symlinks=True)
                runtime = context / "runtime"
                for p in (runtime, *runtime.rglob("*")):
                    if not p.is_symlink():
                        p.chmod(0o700 if p.is_dir() else 0o600)
            command = wrapper("StageBuild", ROOT / "src", identity, image)
            with stage.phase("wrapper-image-build"):
                compile_image(log, [*command, context], name == "user-conflict")
                if name == "user-conflict":
                    return
                stage.check(True, "images build")
            if prepare:
                return
            with stage.phase("container-contract"):
                contract(stage, root, ctr, image, dev, 22229 + ALL.index(name))
            if context != canonical:
                with stage.phase("canonical-wrapper-cache"):
                    compile_image(stage.logs / f"{name}.canonical-build.log", [*command, canonical])
        finally:
            with stage.phase("cleanup"):
                cleanup()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--prepare-only", action="store_true")
    parser.add_argument("stages", nargs="*")
    args = parser.parse_args()
    valid = POSITIVE if args.prepare_only else ALL
    names = args.stages or valid
    if set(names) - set(valid):
        parser.error(f"valid stages are {', '.join(valid)}")
    logs = directory("runtime", "wrapper")
    run_meta(logs)
    with tempfile.TemporaryDirectory() as tmp:
        os.environ["WRAPPER_TESTS"] = str(Path(tmp) / "wrapper.test")
        subprocess.run(
            [
                "bash",
                ROOT / "scripts/build-programs.sh",
                "--wrapper-tests",
                os.environ["WRAPPER_TESTS"],
            ],
            check=True,
        )
        pool = Pool("runtime", os.getenv("JAILBOX_TEST_GATE", "runtime") + "/wrapper", logs, names)
        status = pool.run("prepare" if args.prepare_only else "contract")
    for name, ref in base_images().items():
        if name in names:
            image_meta(logs, name, ref)
    print(f"Results: {pool.passed} passed, {pool.failed} failed\nFull logs: {display(logs)}")
    return status
