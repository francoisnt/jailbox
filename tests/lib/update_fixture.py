"""Dependency pin repository and matching offline release services."""

import json
import sys
import tarfile
from tool_case import Tools

COMMIT = "e" * 40
PINS = """\
CODIUM_VERSION="1.0.1"
CODIUM_COMMIT="cccccccccccccccccccccccccccccccccccccccc"   # kept comment
CODE_VERSION="1.0.0"
REMOTE_SSH_VERSION="0.1.0"
OPEN_REMOTE_SSH_VERSION="0.2.0"
BASE_IMAGE_DEBIAN="debian:12"
BASE_IMAGE_ALPINE="alpine:3.24"
BASE_IMAGE_FEDORA="fedora:41"
"""


class Updates(Tools):
    def setUp(self):
        super().setUp()
        for tool in ("curl", "gh"):
            self.install(tool, "dependency-updates.py")
        self.listing = self.root / "go.json"
        self.listing.write_text(
            json.dumps([{"version": "go" + v, "stable": True} for v in ("1.28.2", "1.27.9")])
        )
        self.env.update(
            PATH=self.path,
            PYTHONDONTWRITEBYTECODE="1",
            GO_RELEASE_LISTING=str(self.listing),
            CODIUM_ARCHIVE=str(self.root / "codium.tar.gz"),
        )
        self.archive(COMMIT)
        self.copy(
            "scripts/apply-updates.py",
            "scripts/plan-updates.py",
            "scripts/gen-tested-matrix.sh",
            "scripts/go-series.sh",
            "scripts/go-version.sh",
            "scripts/plan-release-check.sh",
            "scripts/record-compatibility.sh",
            "scripts/report-release-check.sh",
            "scripts/lib/apply_updates.py",
            "scripts/lib/dependency_updates.py",
            "scripts/lib/dependency_sources.py",
            "scripts/lib/compatibility_history.py",
            "scripts/lib/compatibility-history.sh",
        )
        self.pins = self.put("versions.env", PINS)
        self.mod = self.put("src/go.mod", "module example\n\ngo 1.27\n")
        self.put(
            "Containerfile",
            "FROM debian:trixie\nCOPY --from=docker.io/library/golang:1.27-trixie /usr/local/go /usr/local/go\n",
        )
        self.put("src/container/tinyproxy/Containerfile", "FROM alpine:3.24\n")
        self.put(
            "src/host/frontend/Containerfile.template",
            "# Template\nFROM docker.io/library/debian:12\nRUN true\n",
        )
        self.put(
            "docs/development.md",
            "<!-- BEGIN GENERATED: tested-matrix -->\n<!-- END GENERATED: tested-matrix -->\n",
        )
        self.script("gen-tested-matrix", "--write")
        self.git("init", "-q", "-b", "master")
        self.git("add", ".")
        self.git("commit", "-qm", "fixture")

    def script(self, name, *args, status=0, **env):
        script = self.project / "scripts" / (name + ".py")
        if script.exists():
            return self.command(sys.executable, script, *args, status=status, env=env)
        return super().script(name, *args, status=status, **env)

    def archive(self, commit):
        product = self.root / "product.json"
        product.write_text(json.dumps({"commit": commit}))
        with tarfile.open(self.env["CODIUM_ARCHIVE"], "w:gz") as archive:
            archive.add(product, "./resources/app/product.json")

    def unchanged(self):
        self.assertEqual(self.git("status", "--porcelain"), "")
