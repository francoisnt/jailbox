from pathlib import Path
import sys
import unittest
import os
import shutil
import subprocess
import tempfile

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from distribution import ROOT, platform, image_pins


CORE = Path("cmd/jailcore/internal/resources/_assets")
FRONTEND = Path("cmd/jailbox/_assets")


class Build(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.tree = self.root / "tree"
        self.tools = self.root / "tools"
        self.build = self.tree / "scripts/build-programs.sh"
        self.output = self.tree / "bin"
        for folder in (self.tools, self.build.parent):
            folder.mkdir(parents=True)
        for name in (
            "scripts/build-programs.sh",
            "scripts/go-series.sh",
            "scripts/release-platforms.txt",
            "scripts/lib/render-image.awk",
            "cmd/jailcore/tinyproxy/Containerfile",
            "cmd/jailbox/Containerfile.template",
            "cmd/jailcore/Containerfile.wrapper",
            "cmd/jailcore/tinyproxy/tinyproxy.conf",
            "cmd/jailbox/jailbox.conf.template",
            "go.sum",
            "go.mod",
            "Containerfile",
        ):
            (self.tree / name).parent.mkdir(parents=True, exist_ok=True)
            shutil.copy(ROOT / name, self.tree / name)
        (self.tree / "internal").mkdir()
        self.pins = image_pins(self.tree)
        for tool, source in [("go", "go_build_command.py"), ("podman", "go_build_podman.py")]:
            shutil.copy(ROOT / "tests/fixtures" / source, self.tools / tool)
            (self.tools / tool).chmod(0o755)
        self.source = self.tree / "internal/input with space"
        self.source.write_text("original")
        self.trace = self.root / "trace"
        self.containers = self.root / "containers"
        self.native = platform()
        self.series = subprocess.check_output(
            ["bash", ROOT / "scripts/go-series.sh"], text=True
        ).strip()
        self.env = dict(
            os.environ,
            PATH=f"{self.tools}:{os.environ['PATH']}",
            GO_BUILD_TRACE=str(self.trace),
            GO_BUILD_MARKER="initial",
            GO_BUILD_SERIES=self.series,
            GO_BUILD_CONTAINER_TRACE=str(self.containers),
        )

    def invoke(self, *args, fail=False, **env):
        self.trace.write_bytes(b"")
        result = subprocess.run(["bash", *args], env=self.env | env, capture_output=True)
        self.assertEqual(bool(result.returncode), fail, result)
        return result.stderr

    def layout(self, marker="initial", target=None, output=None):
        directory = output or self.output
        for path, program in [
            ("jailcore", "cmd/jailcore"),
            ("jailbox", "cmd/jailbox"),
            ("native/jailbox-container", "cmd/jailbox-container"),
        ]:
            self.assertEqual(
                (directory / path).read_text(), f"{target or self.native} ./{program} {marker}\n"
            )
        tree = directory / "source" if output else self.tree
        for arch in ("amd64", "arm64"):
            self.assertEqual(
                (tree / CORE / f"linux-{arch}").read_text(),
                f"linux-{arch} ./cmd/jailbox-container {marker}\n",
            )
        self.assertIn("FROM alpine:3.24", (tree / CORE / "Containerfile").read_text().splitlines())
        self.assertIn(
            "FROM docker.io/library/debian:12",
            (tree / FRONTEND / "Containerfile.template").read_text().splitlines(),
        )
        if not output:
            self.assertEqual(os.readlink(directory / "git-remote-jailbox"), "jailcore")
            self.assertFalse((directory / "core").exists())
            self.assertTrue((directory / ".build-fingerprint").is_file())
            self.assertFalse(list(directory.glob(".build.*")))

    def test_checkout(self):
        container = "./cmd/jailbox-container"
        for option, targets in [
            ("--local", [self.native]),
            ("--check-platforms", ["linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64"]),
        ]:
            self.invoke(self.build, option)
            expected = [f"linux-{arch} {container}" for arch in ("amd64", "arm64")]
            for target in targets:
                expected.extend(
                    [
                        f"{target} ./cmd/jailcore",
                        f"{target} ./cmd/jailbox",
                    ]
                )
            if self.native.startswith("darwin"):
                expected.append(f"{self.native} {container}")
            self.assertEqual(self.trace.read_text().splitlines(), expected)
            self.layout()

        def unchanged_after_failure(target, *args):
            before = self.root / "before"
            shutil.copytree(self.output, before, symlinks=True)
            self.invoke(
                self.build, *args, GO_BUILD_FAIL_TARGET=target, GO_BUILD_MARKER="changed", fail=True
            )
            subprocess.run(["diff", "-r", before, self.output], check=True)
            shutil.rmtree(before)

        unchanged_after_failure(
            "linux-amd64" if self.native == "darwin-amd64" else "darwin-amd64", "--check-platforms"
        )
        self.invoke(self.build, "--if-needed", GO_BUILD_FAIL_TARGET=self.native)
        self.assertFalse(self.trace.read_bytes() or self.containers.exists())
        metadata = self.source.stat()
        self.source.write_text("modified")
        os.utime(self.source, ns=(metadata.st_atime_ns, metadata.st_mtime_ns))
        rebuild = [self.build, "--local", "--if-needed"]
        self.invoke(*rebuild, GO_BUILD_MARKER="changed")
        self.layout("changed")
        self.invoke(*rebuild)
        self.assertFalse(self.trace.read_bytes())
        for path in (
            self.tree / CORE / "Containerfile",
            self.tree / FRONTEND / "Containerfile.template",
            self.tree / CORE / "linux-arm64",
            self.output / "jailcore",
            self.output / ".build-fingerprint",
            self.output / "git-remote-jailbox",
        ):
            if path.name in ("jailcore", "linux-arm64"):
                path.write_text("replacement")
            else:
                path.unlink()
            self.invoke(*rebuild)
            self.layout()
        (self.tree / "internal/another-input").write_text("new input")
        unchanged_after_failure(self.native, *rebuild[1:])
        self.invoke(*rebuild, GO_BUILD_MARKER="retry")
        self.layout("retry")
        with self.build.open("a") as stream:
            print("\n# fixture build revision", file=stream)
        move = self.tools / "mv"
        move.write_text(
            '#!/bin/bash\nif [[ $1 = -f && $* = *jailcore* ]]; then exit 42; fi\nexec /bin/mv "$@"\n'
        )
        move.chmod(0o755)
        self.invoke(*rebuild, GO_BUILD_MARKER="partial", fail=True)
        self.assertFalse((self.output / ".build-fingerprint").exists())
        move.unlink()
        self.invoke(*rebuild)
        self.layout()

    def test_direct_test_builds(self):
        wrapper = self.tree / "cmd/jailcore/Containerfile.wrapper"
        for option in ("--wrapper-tests", "--matrix-core"):
            output = self.root / option
            wrapper.write_text(f"{option}\n")
            self.invoke(self.build, option, output, GO_BUILD_MARKER=option)
            self.assertEqual(
                output.read_text(), f"{option}\nlinux-arm64 ./cmd/jailbox-container {option}\n"
            )
            self.layout(option)
            self.invoke(self.build, option, output)
            self.assertFalse(self.trace.read_bytes())

            output.unlink()
            wrapper.write_bytes(b"")
            self.assertIn(
                b"Containerfile.wrapper", self.invoke(self.build, option, output, fail=True)
            )
            self.assertFalse(output.exists())
        self.assertFalse(self.containers.exists())

    def test_images(self):
        args = (self.build, "--local", "--if-needed")
        self.invoke(*args)
        config = self.tree / "cmd/jailcore/tinyproxy/tinyproxy.conf"
        original_config = config.read_bytes()
        config.write_bytes(b"")
        self.assertIn(b"tinyproxy.conf", self.invoke(*args, fail=True))
        self.assertEqual((self.tree / CORE / "tinyproxy.conf").read_bytes(), original_config)
        config.write_bytes(original_config)
        original = self.pins.read_text()
        for bad in (
            "",
            "debian:13 extra",
            "debian:13 ",
            "debian:13\nRUN false",
            'debian:13" AS base #',
            "$(id)",
            "debian:13\t",
        ):
            self.pins.write_text(original.replace("debian:12", bad))
            self.assertIn(b"BASE_IMAGE_DEBIAN", self.invoke(*args, fail=True))
            self.layout()
        self.pins.write_text(original + 'BASE_IMAGE_ALPINE="alpine:3.25"\n')
        self.assertIn(b"BASE_IMAGE_ALPINE", self.invoke(*args, fail=True))
        self.layout()
        self.pins.write_text(
            'BASE_IMAGE_ALPINE=alpine:3.25\nBASE_IMAGE_DEBIAN="debian:13" # updated\n'
        )
        self.invoke(*args)
        for name, base in (
            (CORE / "Containerfile", "alpine:3.25"),
            (FRONTEND / "Containerfile.template", "docker.io/library/debian:13"),
        ):
            self.assertIn("FROM " + base, (self.tree / name).read_text().splitlines())
        template = self.tree / "cmd/jailcore/tinyproxy/Containerfile"
        template.write_text("FROM alpine:latest\n")
        self.assertIn(b"BASE_IMAGE_ALPINE", self.invoke(*args, fail=True))

    def test_container(self):
        file = self.tree / "Containerfile"
        original = file.read_text()
        for variant in ("trixie", "bookworm"):
            stage = self.root / variant
            stage.mkdir()
            file.write_text(
                original.replace(f"golang:{self.series}-trixie", f"golang:{self.series}-{variant}")
            )
            self.invoke(
                "-c",
                'source "$1"; fingerprint=$(source_fingerprint "$ROOT" darwin-arm64); build_in_container darwin-arm64 "$2" "$fingerprint"',
                "bash",
                self.build,
                stage,
                GO_BUILD_EXPECTED_IMAGE=f"docker.io/library/golang:{self.series}-{variant}",
            )
            self.layout(target="darwin-arm64", output=stage / "programs")
            self.assertFalse((stage / "source/bin").exists())
        self.assertEqual(self.containers.read_text().splitlines(), ["darwin-arm64"] * 2)
        file.write_text(original.replace(f"golang:{self.series}-trixie", "golang:1.0-bookworm"))
        self.assertIn(
            b"does not match the Go series",
            self.invoke("-c", 'source "$1"; go_build_image', "bash", self.build, fail=True),
        )
        file.write_text(original)
        self.containers.write_bytes(b"")
        self.invoke(self.build)
        self.layout()
        self.assertEqual(
            self.containers.read_text().splitlines(),
            [] if Path("/run/jailbox-sshd").is_dir() else [self.native],
        )


if __name__ == "__main__":
    unittest.main()
