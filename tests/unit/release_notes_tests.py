#!/usr/bin/env python3
import base64
from contextlib import contextmanager
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from types import SimpleNamespace
import unittest
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "scripts/lib"))
sys.path.insert(0, str(ROOT / "tests/fixtures/release"))
import go_versions
import publish_release as publication
import release_notes as notes
import public_api
from compatibility_history import release_row
from github_release import GitHubRelease

BASE_PINS = {
    "CODE_VERSION": "1.145.0",
    "CODIUM_VERSION": "1.145.7",
    "CODIUM_COMMIT": "a" * 40,
    "REMOTE_SSH_VERSION": "0.128.0",
    "OPEN_REMOTE_SSH_VERSION": "0.6.2",
    "BASE_IMAGE_DEBIAN": "debian:12",
    "BASE_IMAGE_ALPINE": "alpine:3.24",
    "BASE_IMAGE_FEDORA": "fedora:44",
}
OBSERVED = {
    "TESTED_AT": "2026-11-24T11:00:00Z",
    "TEST_RUN_URL": "https://github.com/example/repo/actions/runs/78/attempts/2",
    "RUNTIME_PODMAN_VERSION": "5.8.1",
}
HIGHLIGHTS = b"- Upgrade with **this command**.\n\n  `jailbox --version`  \n- Next change.\n\n"
GO_VERSION = go_versions.module_series() + ".3"
ASSESSED = ["--assessed-go-version", GO_VERSION]
WORKFLOW_ENV = {"RELEASE_EVENT": "push", "GITHUB_OUTPUT": "outputs"}
MATRIX = "<!-- BEGIN GENERATED: tested-matrix -->\n{}\n<!-- END GENERATED: tested-matrix -->\n"
BADGE_URL = "https://github.com/example/repo/actions/workflows/checks.yml"
CI_BADGE = "[![PR checks](" + BADGE_URL + "/badge.svg{})](" + BADGE_URL + ")\n"


class ReleaseCommitTests(unittest.TestCase):
    def test_only_image_paths_read_pins(self):
        for path in ("README.md", "docs/development.md", *notes.MODULES, *notes.IMAGE_PATHS):
            with (
                self.subTest(path=path),
                patch.object(
                    notes, "git", side_effect=[b"commit\0subject\0body\0", path.encode(), b"parent"]
                ),
                patch.object(notes, "pins_at", return_value={}) as pins,
                patch.object(notes, "file_at", return_value=b""),
            ):
                list(notes.release_commits("parent", "commit"))
                self.assertEqual(pins.call_count, 2 if path in notes.IMAGE_PATHS else 0)


class ReleaseNotesTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory()
        self.addCleanup(temp.cleanup)
        self.work = Path(temp.name)
        self.repo = self.work / "checkout"
        self.repo.mkdir()
        self.env = dict(
            os.environ,
            ASSESSED_GO_VERSION=GO_VERSION,
            RESOLVED_GO_VERSION=GO_VERSION,
            GIT_CONFIG_NOSYSTEM="1",
            GIT_CONFIG_GLOBAL=os.devnull,
            GIT_AUTHOR_NAME="Fixture",
            GIT_AUTHOR_EMAIL="fixture@example.invalid",
            GIT_COMMITTER_NAME="Fixture",
            GIT_COMMITTER_EMAIL="fixture@example.invalid",
        )
        for name in (
            "GITHUB_OUTPUT",
            "RELEASE_HIGHLIGHTS",
            "FIRST_MAJOR",
            "BUMP",
            "RELEASE_BRANCH",
        ):
            self.env.pop(name, None)
        self.git("init", "-q", "--initial-branch=master")
        for name in (
            "scripts/release.py",
            "scripts/select_release_request.py",
            "go.mod",
            "scripts/record_compatibility.py",
            "scripts/lib/compatibility_branch.py",
            "scripts/lib/release_git.py",
            "scripts/lib/go_versions.py",
            "scripts/go-series.sh",
            "scripts/lib/release_selection.py",
            "scripts/lib/compatibility_history.py",
            "scripts/lib/dependency_updates.py",
            "scripts/lib/public_api.py",
            "scripts/lib/release_notes.py",
        ):
            path = self.repo / name
            path.parent.mkdir(parents=True, exist_ok=True)
            shutil.copyfile(ROOT / name, path)
        for package in ("configapi", "cmd/apidiff"):
            path = Path("internal") / package
            shutil.copytree(ROOT / path, self.repo / path)
        self.api = Path("internal/configapi/api.go")
        self.put(self.api, (ROOT / self.api).read_text().replace('"DEV_IMAGE"', '"ORIGINAL"'))
        self.put("README.md", "# Example\n" + CI_BADGE.format(""))
        self.write_pins(BASE_PINS)
        self.put("cmd/jailbox/Containerfile.template", "FROM docker.io/library/debian:12\n")
        self.put("docs/development.md", MATRIX.format("fedora:44"))
        self.base = self.commit("First shipped file")
        self.git("tag", "v1.2.3")
        # The top version wins even when another tag points at the same commit.
        self.git("tag", "v0.9.0")
        self.bin = self.work / "bin"
        self.bin.mkdir()
        self.env.update(
            PATH=str(self.bin) + os.pathsep + self.env["PATH"],
            CODEX_MARKDOWN=str(self.work / "draft.md"),
            CODEX_CALLS=str(self.work / "calls"),
        )
        shutil.copyfile(ROOT / "tests/fixtures/release/codex", self.bin / "codex")
        (self.bin / "codex").chmod(0o755)
        (self.work / "draft.md").write_bytes(HIGHLIGHTS)

    def run_cmd(self, *command, check=True, input_text=None, **env):
        stdin = {"stdin": subprocess.DEVNULL} if input_text is None else {"input": input_text}
        return subprocess.run(
            command,
            cwd=self.repo,
            env={**self.env, **env},
            capture_output=True,
            text=True,
            check=check,
            **stdin,
        )

    def git(self, *args):
        return self.run_cmd("git", *args).stdout.strip()

    def put(self, path, text):
        file = self.repo / path
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(text, encoding="utf-8")

    def write_pins(self, pins):
        self.put("versions.env", "".join(f'{key}="{value}"\n' for key, value in pins.items()))

    def commit(self, subject, *args):
        self.git("add", ".")
        self.git("commit", "-qm", subject, *args)
        return self.git("rev-parse", "HEAD")

    def remote(self):
        remote = self.work / "remote.git"
        self.git("init", "--bare", "--initial-branch=master", str(remote))
        self.git("remote", "add", "origin", str(remote))
        self.git("push", "-u", "--tags", "origin", "master")
        return remote

    def render(self, target, *args, **env):
        return self.run_cmd(
            "python3",
            "scripts/lib/release_notes.py",
            "render",
            "v2.0.0",
            "v1.2.3",
            self.base,
            target,
            *args,
            **env,
        ).stdout

    def test_exact_range_interface_dependencies_and_observations(self):
        pins = dict(BASE_PINS, BASE_IMAGE_DEBIAN="debian:13", BASE_IMAGE_FEDORA="fedora:45")
        self.write_pins(pins)
        self.put("cmd/jailbox/Containerfile.template", "FROM docker.io/library/debian:13\n")
        self.put("docs/development.md", MATRIX.format("fedora:45"))
        self.commit("Pin-only commit with generated files")
        self.put("README.md", "# Example\n" + CI_BADGE.format("?event=pull_request"))
        self.put("docs/development.md", MATRIX.format("New CI instructions"))
        self.commit("Documentation updates for maintainers")
        self.put("README.md", "# First launch\n" + CI_BADGE.format("?event=push"))
        self.commit("Explain how to launch jailbox")
        self.put("cmd/jailcore/internal/example/run.go", "package example\n")
        self.commit("Build input changed")
        self.put("tests/example.sh", "# fixture change\n")
        self.put("cmd/jailcore/internal/example/run_test.go", "package example\n")
        self.commit("Test-only commit")
        self.put("internal/cmd/apidiff/testdata/example.txt", "fixture\n")
        self.put("internal/configapi/cmd/print/README.md", "Printer instructions\n")
        self.commit("Release tooling only")
        self.git("switch", "-c", "feature")
        self.put(
            self.api, (self.repo / self.api).read_text().replace('"ORIGINAL"', '"REPLACEMENT"')
        )
        self.commit("Replace configuration key")
        self.git("switch", "master")
        self.git("merge", "--no-ff", "-m", "Merge feature branch", "feature")
        target = self.git("rev-parse", "HEAD")
        self.put("README.md", "# Uncommitted text\n")
        self.put("versions.env", 'BASE_IMAGE_DEBIAN="debian:99"\n')
        draft = self.run_cmd(
            "python3",
            "scripts/release.py",
            "--dry-run",
            "--yes",
            CODEX_EXPECT_INTERFACE_CHANGE="- Added `REPLACEMENT`",
            CODEX_EXPECT_DEPENDENCY_CHANGE="`debian:12` → `debian:13`",
        )
        self.assertIn(HIGHLIGHTS.decode(), draft.stdout)
        rendered = self.render(target, "--verified", **OBSERVED)
        self.assertEqual(rendered, self.render(target, "--verified", **OBSERVED))
        self.assertIn("**Breaking** — removed `ORIGINAL`", rendered)
        self.assertIn("Added `REPLACEMENT`", rendered)
        self.assertIn("- Build input changed", rendered)
        self.assertNotIn("Pin-only commit", rendered)
        self.assertNotIn("Documentation updates for maintainers", rendered)
        self.assertIn("- Explain how to launch jailbox", rendered)
        self.assertNotIn("Test-only commit", rendered)
        self.assertNotIn("Release tooling only", rendered)
        self.assertNotIn("Merge feature branch", rendered)
        self.assertNotIn("debian:99", rendered)
        deps, verified = rendered.split("## Dependency changes")[1].split("## Verified with")
        self.assertIn("`debian:12` → `debian:13`", deps)
        self.assertNotIn("fedora:", deps)
        self.assertNotIn("1.145.0", deps)
        row = release_row("v2.0.0", target, pins, OBSERVED)
        for key in (
            "run_url",
            "tested_at",
            "CODE_VERSION",
            "REMOTE_SSH_VERSION",
            "CODIUM_VERSION",
            "CODIUM_COMMIT",
            "OPEN_REMOTE_SSH_VERSION",
            "BASE_IMAGE_FEDORA",
            "RUNTIME_PODMAN_VERSION",
        ):
            self.assertIn(row[key], verified)
        self.assertIn("Linux runtime", verified)
        self.assertIn("macOS (Intel, Apple Silicon)", verified)
        self.assertIn(f"/compare/v1.2.3...{target}", rendered)

    def test_guide_and_lifecycle_membership(self):
        for name in ("automation", "development"):
            self.put(f"docs/{name}.md", (ROOT / f"docs/{name}.md").read_text())
        tool = ["python3", "scripts/lib/public_api.py"]
        original = (ROOT / self.api).read_text()
        self.put(self.api, original)
        self.run_cmd(*tool, "--check")
        self.put(
            self.api,
            original.replace(
                "lifecycle(stopCommand),",
                'lifecycle(stopCommand), lifecycle(Command{Name:"sample", Help:"Sample"}), Command{Name:"inspect", Help:"Inspect"},',
            ),
        )
        self.assertEqual(
            self.run_cmd(*tool, "--list", "lifecycle").stdout.splitlines(),
            ["up", "stop", "sample", "reset", "--clean"],
        )
        stale = self.run_cmd(*tool, "--check", check=False)
        self.assertNotEqual(stale.returncode, 0)
        self.assertIn("stale command reference", stale.stderr)
        self.run_cmd(*tool, "--write")
        self.run_cmd(*tool, "--check")
        self.put(self.api, original.replace('"machine", "4g"', '"machine", "8g"'))
        stale = self.run_cmd(*tool, "--check", check=False)
        self.assertNotEqual(stale.returncode, 0)
        self.assertIn("docs/development.md Default for MEMORY_LIMIT must be `8g`", stale.stderr)
        self.put(self.api, original.replace('"DEV_IMAGE"', '"FUTURE"'))
        missing = self.run_cmd(*tool, "--check", check=False)
        self.assertNotEqual(missing.returncode, 0)
        self.assertIn("FUTURE", missing.stderr)

    def test_selected_toolchain_and_failed_comparison(self):
        # Hide any default Go installation, then model setup-go adding the chosen one.
        go = shutil.which("go")
        fallback = self.bin / "go"
        fallback.write_text("#!/bin/sh\nexit 91\n")
        fallback.chmod(0o755)
        select = ["python3", "scripts/release.py", "--print-version"]
        self.assertNotEqual(self.run_cmd(*select, check=False).returncode, 0)
        selected = self.work / "selected"
        selected.mkdir()
        (selected / "go").symlink_to(go)
        self.env["PATH"] = str(selected) + os.pathsep + self.env["PATH"]
        self.assertEqual(self.run_cmd(*select).stdout, "v1.2.4\n")
        self.assertIn("Verified with", self.render(self.base, "--verified", **OBSERVED))
        for wrong in ("unchanged other..range\n", ""):
            with patch.object(public_api, "run_go", return_value=wrong):
                with self.assertRaises(ValueError):
                    public_api.compare(self.repo, self.base, self.base)
        # Even a complete report cannot authorize a release after a failed producer.
        (selected / "go").unlink()
        fallback.write_text(f"#!/bin/sh\necho 'unchanged {self.base}..{self.base}'\nexit 42\n")
        refused = self.run_cmd(*select, check=False)
        self.assertNotEqual(refused.returncode, 0)
        self.assertEqual(refused.stdout, "")

    def test_wrong_revision_cannot_supply_matrix_expectations(self):
        api = public_api.surface(self.repo)
        self.put(self.api, (self.repo / self.api).read_text() + "\n// New revision\n")
        with patch.object(public_api, "run_go", return_value=json.dumps(api)):
            with self.assertRaisesRegex(ValueError, "revision"):
                public_api.surface(self.repo)

    def test_one_local_recommendation_before_selection(self):
        self.put("cmd/jailbox/main.go", "update\n")
        target = self.commit("Reject old values")
        self.env.update(CODEX_BUMP="major", CODEX_REASON="Older inputs fail.")
        for answer, expected in (("\n", "v1.2.4"), ("minor\n", "v1.3.0")):
            preview = self.run_cmd(
                "python3", "scripts/release.py", "--dry-run", input_text=answer
            ).stdout
            prompt = preview.index("request a higher bump")
            self.assertIn("Automatic bump: patch", preview[:prompt])
            self.assertIn("Codex recommends major — Older inputs fail.", preview[:prompt])
            self.assertIn(HIGHLIGHTS.decode(), preview[:prompt])
            self.assertIn("Selected version: " + expected, preview)
            args = ["--bump", answer.strip()] if answer.strip() else []
            self.assertEqual(
                self.run_cmd(
                    "python3", "scripts/release.py", "--print-version", *args
                ).stdout.strip(),
                expected,
            )
            selected = self.run_cmd(
                "python3",
                "scripts/select_release_request.py",
                RELEASE_EVENT="workflow_dispatch",
                BUMP=answer.strip() or "auto",
            )
            self.assertEqual(selected.stdout.strip(), expected)
        self.assertEqual((self.work / "calls").read_text(), "draft\ndraft\n")
        for bad in ("unknown", ""):
            preview = self.run_cmd(
                "python3", "scripts/release.py", "--dry-run", "--yes", CODEX_BUMP=bad
            ).stdout
            self.assertNotIn("Older inputs fail.", preview)
            self.assertIn(HIGHLIGHTS.decode(), preview)
            self.assertIn("Selected version: v1.2.4", preview)
        self.assertNotIn("Older inputs fail.", self.render(target))

    def test_same_names_still_report_structural_changes(self):
        api = (self.repo / self.api).read_text()
        self.put(
            self.api,
            api.replace(
                '"ORIGINAL", "scalar", "machine"', '"ORIGINAL", "scalar", "frontend"'
            ).replace('"running|stopped|absent"', '"running|stopped"'),
        )
        target = self.commit("Change namespace and status field")
        body = self.render(target)
        for change in (
            "changed `ORIGINAL` from machine scalar to frontend scalar",
            "changed `status.state`",
        ):
            self.assertIn("**Breaking** — " + change, body)
        self.assertEqual(
            self.run_cmd("python3", "scripts/release.py", "--print-version").stdout, "v2.0.0\n"
        )

    def test_manual_bump_only_after_v052(self):
        self.git("tag", "-d", "v1.2.3", "v0.9.0")
        original = (self.repo / self.api).read_text()
        (self.repo / self.api).unlink()
        previous = self.commit("No readable declarations")
        self.git("tag", "v0.5.2")
        self.put(self.api, original)
        release = ["python3", "scripts/release.py"]
        select = ["python3", "scripts/select_release_request.py"]
        minor = ["--bump", "minor"]
        # The candidate must still have readable committed declarations.
        invalid = self.run_cmd(*release, "--print-version", *minor, check=False)
        self.assertNotEqual(invalid.returncode, 0)
        self.assertEqual(invalid.stdout, "")
        target = self.commit("Split CLI")
        refused = self.run_cmd(*release, "--print-version", check=False)
        self.assertNotEqual(refused.returncode, 0)
        self.assertIn("--bump minor", refused.stderr)
        workflow = {"RELEASE_EVENT": "workflow_dispatch"}
        self.assertNotEqual(
            self.run_cmd(*select, check=False, BUMP="auto", **workflow).returncode, 0
        )
        self.assertEqual(self.run_cmd(*select, BUMP="minor", **workflow).stdout, "v0.6.0\n")
        preview = self.run_cmd(*release, "--dry-run", "--yes", *minor).stdout
        self.assertIn("Selected version: v0.6.0", preview)
        render = ["python3", "scripts/lib/release_notes.py", "render", "v0.6.0"]
        body = self.run_cmd(*render, "v0.5.2", previous, target).stdout
        for output in (preview, body):
            self.assertIn(
                "## Interface changes\n\nSkipped automatic interface comparison with v0.5.2", output
            )

        # The very same unreadable commit must fail under any other version.
        self.git("tag", "v0.5.3", previous)
        for command in (
            [*release, "--print-version"],
            [*release, "--print-version", *minor],
            [*render, "v0.5.3", previous, target],
        ):
            result = self.run_cmd(*command, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout, "")

    def test_module_move_keeps_earlier_runtime_changes(self):
        self.put("src/host/core/main.go", "package main\n")
        self.put("src/go.mod", "module example\ngo 1.25\n")
        self.put("src/host/frontend/Containerfile.template", "FROM docker.io/library/debian:12\n")
        self.commit("Earlier runtime")
        self.put("src/host/core/main.go", "package main\n// change\n")
        self.commit("Earlier command")
        self.put("src/internal/cmd/helper.go", "package main\n")
        self.put("src/internal/configapi/cmd/print/main.go", "package main\n")
        self.put("src/go.mod", "module example\ngo 1.26\n")
        self.write_pins(dict(BASE_PINS, BASE_IMAGE_DEBIAN="debian:13"))
        self.put("src/host/frontend/Containerfile.template", "FROM docker.io/library/debian:13\n")
        self.commit("Earlier maintenance")
        self.put("cmd/jailcore/main.go", "package main\n")
        body = self.render(self.commit("Current command"))
        self.assertIn("- Earlier command", body)
        self.assertIn("- Current command", body)
        self.assertNotIn("Earlier maintenance", body)

    def test_build_script_history_across_renames(self):
        for name in ("build_tarball", "go_version"):
            for era, stem in (("old", name.replace("_", "-")), ("new", name)):
                self.put(f"scripts/{stem}.py", "# build change\n")
                self.commit(f"Change {era} {name.replace('_', ' ')}")
        body = self.render(self.git("rev-parse", "HEAD"))
        for era in ("old", "new"):
            for script in ("build tarball", "go version"):
                self.assertIn(f"- Change {era} {script}\n", body)

    def test_automatic_comparison_after_transition(self):
        self.git("tag", "-d", "v1.2.3", "v0.9.0")
        self.git("tag", "v0.6.0")
        original = (self.repo / self.api).read_text()
        self.put(
            self.api,
            original.replace('{"ORIGINAL",', '{"EXTRA", "scalar", "machine", ""},\n{"ORIGINAL",'),
        )
        self.commit("Add setting")
        preview = ["python3", "scripts/release.py", "--dry-run", "--yes"]
        added = self.run_cmd(*preview).stdout
        self.assertIn("Selected version: v0.6.1", added)
        self.assertIn("- Added `EXTRA`", added)
        self.git("tag", "v0.6.1")
        self.put(self.api, original)
        self.commit("Remove setting")
        removed = self.run_cmd(*preview).stdout
        self.assertIn("Selected version: v0.7.0", removed)
        self.assertIn("- **Breaking** — removed `EXTRA`", removed)

    def test_missing_committed_declarations(self):
        original = (self.repo / self.api).read_text()
        (self.repo / self.api).unlink()
        target = self.commit("Missing declarations")
        self.put(self.api, original)
        for cmd in (
            ["python3", "scripts/release.py", "--print-version"],
            [
                "python3",
                "scripts/lib/release_notes.py",
                "render",
                "v1.2.4",
                "v1.2.3",
                self.base,
                target,
            ],
        ):
            result = self.run_cmd(*cmd, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(result.stdout, "")

    def test_pin_addition_removal_and_initial_notes(self):
        self.write_pins(
            {key: value for key, value in BASE_PINS.items() if key != "BASE_IMAGE_ALPINE"}
        )
        target = self.commit("Remove proxy pin")
        self.assertIn("removed `alpine:3.24`", self.render(target))
        self.git("tag", "-f", "v1.2.3", target)
        self.base = target
        self.write_pins(BASE_PINS)
        target = self.commit("Add proxy pin")
        self.assertIn("added `alpine:3.24`", self.render(target))
        self.git("tag", "-d", "v1.2.3", "v0.9.0")
        preview = self.run_cmd(
            "python3", "scripts/release.py", "--dry-run", "--yes", CODEX_TEST_MODE="fail"
        ).stdout
        self.assertIn("Selected version: v0.1.0", preview)
        self.assertIn("Initial public release", preview)
        self.assertIn("First shipped file", preview)
        self.assertIn("Pending release CI.", preview)
        self.assertNotIn("## Interface changes", preview)
        self.assertNotIn("Full Git comparison", preview)
        self.assertEqual((self.work / "calls").read_text(), "draft\n")

    def test_reviewed_notes_after_raising_version(self):
        self.put("plans/research/v1.2.4-release-notes.md", "First preview")
        path = "plans/research/v2.0.0-release-notes.md"
        reviewed = "### Final preview\n\n" + "Keep this line.  \n" * 300
        self.put(path, reviewed)
        target = self.commit("Review both versions")
        self.remote()
        result = self.run_cmd("python3", "scripts/release.py", *ASSESSED, input_text="major\ny\n")
        first, final = result.stdout.split("request a higher bump")
        self.assertIn("First preview", first)
        self.assertNotIn(reviewed, first)
        self.assertNotIn("First preview", final)
        self.assertLess(
            final.index(reviewed), final.index("Dispatch the release workflow for v2.0.0")
        )
        self.assertFalse((self.work / "calls").exists())
        self.git("fetch", "--tags", "origin")
        tag = self.git("tag", "--list", "release-request-*")
        annotation = self.git("cat-file", "tag", tag)
        self.assertNotIn("Final preview", annotation)
        self.assertNotIn(base64.b64encode(reviewed.encode()).decode(), annotation)
        self.put(path, "Uncommitted replacement")
        for event in ("push", "workflow_dispatch"):
            self.run_cmd(
                "python3",
                "scripts/select_release_request.py",
                RELEASE_EVENT=event,
                REQUEST_TAG=tag,
                BUMP="major",
                GITHUB_OUTPUT=event,
            )
            output = (self.repo / event).read_text()
            self.assertIn("version=v2.0.0\n", output)
            self.assertIn("highlights=\n", output)
        body = self.render(
            target,
            "--verified",
            RELEASE_HIGHLIGHTS=base64.b64encode(HIGHLIGHTS).decode(),
            **OBSERVED,
        )
        self.assertIn("## Highlights\n\n" + reviewed + "\n\n## Verified with", body)
        self.assertNotIn(HIGHLIGHTS.decode(), body)
        self.assertIn("## Install or upgrade", body)

    def test_unusable_reviewed_notes_stop_release(self):
        path = self.repo / "plans/research/v1.2.4-release-notes.md"
        path.parent.mkdir(parents=True)
        for data in (b"", b"  \n", b"\xff", None):
            if data is None:
                path.unlink()
                path.symlink_to("../../README.md")
            else:
                path.write_bytes(data)
            target = self.commit("Unusable reviewed notes")
            for command in (
                ["scripts/release.py", "--dry-run", "--yes"],
                ["scripts/select_release_request.py"],
                ["scripts/lib/release_notes.py", "render", "v1.2.4", "v1.2.3", self.base, target],
            ):
                result = self.run_cmd(
                    "python3", *command, RELEASE_EVENT="workflow_dispatch", check=False
                )
                self.assertNotEqual(result.returncode, 0)
                self.assertFalse(result.stdout)
        self.assertFalse((self.work / "calls").exists())

    def test_local_request_direct_dispatch_and_reused_ref(self):
        self.put("cmd/jailbox/main.go", "update\n")
        summary = "The installer explains how to update an existing sandbox."
        plan_text = "The installer should show which release it installed."
        self.put("plans/archive/fixture.md", f"# Fixture plan\n\n{plan_text}\n")
        target = self.commit("Shipped update", "-m", summary)
        self.env.update(
            CODEX_EXPECT_SUMMARY=summary,
            CODEX_EXPECT_PLAN=plan_text,
            CODEX_REPO=str(self.repo),
            CODEX_BUMP="major",
            CODEX_REASON="Check behavior.",
        )
        remote = self.remote()
        # Fetching tags may also update remote-tracking refs (including origin/HEAD).
        before = self.git("show-ref", "--heads", "--tags")
        trace = self.work / "preview-git"
        # Verify that release Git operations run from the project root.
        wrapper_bin = self.work / "wrapper-bin"
        wrapper_bin.mkdir()
        git_wrapper = wrapper_bin / "git"
        git_wrapper.write_text(
            "#!/bin/bash\n"
            '[[ "$(pwd -P)" == "$RELEASE_GIT_TEST_ROOT" && ${1:-} != -C ]] || exit 1\n'
            'exec "$RELEASE_GIT_TEST_REAL" "$@"\n'
        )
        git_wrapper.chmod(0o755)
        wrapper_env = dict(
            PATH=str(wrapper_bin) + os.pathsep + self.env["PATH"],
            RELEASE_GIT_TEST_REAL=shutil.which("git"),
            RELEASE_GIT_TEST_ROOT=str(self.repo.resolve()),
        )
        preview = self.run_cmd(
            "bash",
            "-c",
            "cd internal && python3 ../scripts/release.py --dry-run",
            input_text="minor\n",
            GIT_TRACE=str(trace),
            **wrapper_env,
        )
        self.assertIn("request a higher bump", preview.stdout)
        self.assertIn("Dry run: no release dispatched.", preview.stdout)
        self.assertIn(HIGHLIGHTS.decode(), preview.stdout)
        self.assertEqual((self.work / "calls").read_text(), "draft\n")
        self.assertEqual(self.git("status", "--porcelain"), "")
        self.assertEqual(self.git("show-ref", "--heads", "--tags"), before)
        self.assertEqual(
            self.git("ls-remote", "--refs", "origin", "refs/tags/release-request-*"), ""
        )
        self.assertNotIn("git mktag", trace.read_text())
        self.assertNotIn("git push", trace.read_text())

        result = self.run_cmd(
            "python3", "scripts/release.py", "--yes", *ASSESSED, "--bump", "minor", **wrapper_env
        )
        self.assertIn(HIGHLIGHTS.decode(), result.stdout)
        self.assertIn("Requested minimum bump minor", result.stdout)
        self.assertEqual(
            result.stdout.split("Selected version:", 1)[0],
            preview.stdout.split("Automatic bump:", 1)[0],
        )
        self.assertIn(
            result.stdout.split("Selected version:", 1)[1].split("Pushed ", 1)[0], preview.stdout
        )
        self.assertEqual((self.work / "calls").read_text(), "draft\ndraft\n")
        ((_, ref),) = (
            line.split("\t")
            for line in self.git(
                "ls-remote", "--refs", "origin", "refs/tags/release-request-*"
            ).splitlines()
        )
        tag = ref.removeprefix("refs/tags/")
        self.git("fetch", "--tags", "origin")
        selected = self.run_cmd(
            "python3", "scripts/select_release_request.py", REQUEST_TAG=tag, **WORKFLOW_ENV
        )
        outputs = dict(
            line.split("=", 1) for line in (self.repo / "outputs").read_text().splitlines()
        )
        self.assertEqual(outputs["version"], "v1.3.0")
        self.assertIn("Requested minimum bump minor", selected.stderr)
        self.assertEqual(outputs["previous_commit"], self.base)
        self.assertEqual(outputs["previous_tag"], "v1.2.3")
        self.assertEqual(outputs["commit"], target)
        self.assertEqual(base64.b64decode(outputs["highlights"]), HIGHLIGHTS)
        self.assertIn(
            HIGHLIGHTS.decode(), self.render(target, RELEASE_HIGHLIGHTS=outputs["highlights"])
        )

        direct = self.run_cmd(
            "python3",
            "scripts/select_release_request.py",
            RELEASE_EVENT="workflow_dispatch",
            GITHUB_OUTPUT="direct",
        )
        self.assertIn("Public API items were unchanged", direct.stderr)
        self.assertIn("highlights=\n", (self.repo / "direct").read_text())
        self.assertIn("Shipped update", self.render(target))
        self.assertEqual((self.work / "calls").read_text(), "draft\ndraft\n")

        # The unchanged request no longer matches after another version ships.
        self.git("tag", "v1.2.4", self.base)
        mismatch = self.run_cmd(
            "python3",
            "scripts/select_release_request.py",
            REQUEST_TAG=tag,
            **dict(WORKFLOW_ENV, GITHUB_OUTPUT="mismatch"),
        )
        self.assertIn("invalid for this release", mismatch.stderr)
        self.assertIn("highlights=\n", (self.repo / "mismatch").read_text())
        self.git("tag", "-d", "v1.2.4")
        # Same commit and range, but a replacement object at the triggering ref.
        self.git("tag", "-fa", tag, "-m", "Replacement annotation", target)
        self.git("push", "--force", "origin", ref)
        replaced = self.run_cmd(
            "python3",
            "scripts/select_release_request.py",
            REQUEST_TAG=tag,
            check=False,
            **dict(WORKFLOW_ENV, GITHUB_OUTPUT="replaced"),
        )
        self.assertNotEqual(replaced.returncode, 0)
        self.assertIn("request tag object changed", replaced.stderr)
        self.assertFalse((self.repo / "replaced").exists())
        self.run_cmd(
            "python3",
            "scripts/select_release_request.py",
            "--cleanup",
            REQUEST_TAG=tag,
            RELEASE_EVENT="push",
        )
        self.assertTrue(self.git("--git-dir", str(remote), "rev-parse", "--verify", ref))

    def wait_for_codex_error(self, process):
        # The fixture records the call only after flushing its error events.
        deadline = time.monotonic() + 60
        while not (self.work / "calls").exists():
            self.assertIsNone(process.poll(), "process exited before Codex reported its error")
            self.assertLess(time.monotonic(), deadline, "Codex did not report its error")
            time.sleep(0.02)

    def test_offline_and_invalid_codex_drafts(self):
        self.put("cmd/jailbox/main.go", "update\n")
        target = self.commit("Git fallback")
        self.git("remote", "add", "origin", str(self.work / "missing.git"))
        preview = self.run_cmd("python3", "scripts/release.py", "--dry-run", "--yes")
        self.assertIn("using local tags only", preview.stderr)
        self.assertIn(
            f"Drafting release highlights with Codex ({notes.CODEX_TIMEOUT}-second limit).",
            preview.stderr,
        )
        self.assertNotIn("Time budget [", preview.stderr)
        self.assertIn("Selected version: v1.2.4", preview.stdout)
        self.assertEqual(preview.stdout.count(HIGHLIGHTS.decode()), 1)
        self.assertNotIn("[CODEX TOOL]", preview.stderr)
        self.assertIn("Codex fixture startup warning", preview.stderr)
        self.assertNotIn("[CODEX TOOL]", preview.stdout)
        self.assertNotIn("\x1b[", preview.stderr)
        self.assertNotIn("Tool result omitted from terminal", preview.stderr)
        self.assertNotIn("Upgrade with **this command**", preview.stderr)
        fallback = self.run_cmd(
            "python3", "scripts/release.py", "--dry-run", "--yes", CODEX_TEST_MODE="fail"
        )
        self.assertIn("Git fallback", fallback.stdout)
        self.assertIn("using Git highlights", fallback.stderr)
        self.assertEqual(fallback.stderr.count("Fixture connection lost"), 1)
        popen = subprocess.Popen

        @contextmanager
        def start(command, **kwargs):
            with popen(command, **kwargs) as process:
                if command[0] != str(self.bin / "codex") or mode not in ("timeout", "linger"):
                    yield process
                    return
                try:
                    # Start the short deadline only once the fixture is ready.
                    if mode == "timeout":
                        self.wait_for_codex_error(process)
                    else:
                        self.assertEqual(process.wait(timeout=60), 0)
                    yield process
                    # Codex exited, but its child still holds stdout open.
                    if mode == "linger":
                        os.killpg(process.pid, 0)
                finally:
                    if mode == "linger" or process.poll() is None:
                        try:
                            os.killpg(process.pid, signal.SIGKILL)
                        except ProcessLookupError:
                            pass

        with (
            patch.object(notes, "ROOT", self.repo),
            patch.dict(os.environ, self.env),
            patch.object(subprocess, "Popen", start),
        ):
            for mode, text in (
                ("linger", HIGHLIGHTS),
                ("timeout", HIGHLIGHTS),
                ("fail", HIGHLIGHTS),
                ("output", b"   \n"),
                ("output", b"x" * (notes.MAX_HIGHLIGHT_BYTES + 1)),
            ):
                with (
                    self.subTest(mode=mode, size=len(text)),
                    patch.dict(os.environ, CODEX_TEST_MODE=mode),
                    patch.object(
                        notes, "CODEX_TIMEOUT", 0.2 if mode in ("timeout", "linger") else 60
                    ),
                    patch.object(notes.sys, "stderr", io.StringIO()) as diagnostics,
                ):
                    (self.work / "calls").unlink(missing_ok=True)
                    (self.work / "draft.md").write_bytes(text)
                    self.assertEqual(
                        notes.draft_highlights(
                            SimpleNamespace(
                                previous=self.base,
                                target=target,
                                tag="v1.2.3",
                                automatic="patch",
                                changes="",
                            )
                        ),
                        (HIGHLIGHTS.decode() if mode == "linger" else "", ""),
                    )
                    self.assertEqual("Codex timed out" in diagnostics.getvalue(), mode == "timeout")
                    if mode in ("timeout", "fail"):
                        self.assertEqual(diagnostics.getvalue().count("Fixture connection lost"), 1)
        self.assertIn("Git fallback", self.render(target, RELEASE_HIGHLIGHTS="invalid base64"))

    def test_interrupting_draft_cancels_release(self):
        self.remote()
        pids = self.work / "codex-pids"
        env = dict(self.env, CODEX_TEST_MODE="timeout", CODEX_FIXTURE_PIDS=str(pids))
        child_stopped = False
        with subprocess.Popen(
            ["python3", "scripts/release.py", "--yes", *ASSESSED],
            cwd=self.repo,
            env=env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            start_new_session=True,
            # A suite started as a background shell job can inherit ignored SIGINT.
            preexec_fn=lambda: signal.signal(signal.SIGINT, signal.SIG_DFL),
        ) as process:
            try:
                self.wait_for_codex_error(process)
                draft_pid, codex_pid = map(int, pids.read_text().split())
                # Interrupt the release process while it waits for Codex.
                os.kill(draft_pid, signal.SIGINT)
                stdout, stderr = process.communicate(timeout=10)
                self.assertEqual(process.returncode, 130, stdout + stderr)
                self.assertIn("Release cancelled.", stderr)
                self.assertEqual(stderr.count("Fixture connection lost"), 1)
                self.assertNotIn("Traceback", stderr)
                self.assertNotIn("using Git highlights", stderr)
                self.assertNotIn("## Highlights", stdout)
                with self.assertRaises(ProcessLookupError):
                    os.killpg(codex_pid, 0)
                child_stopped = True
                self.assertEqual(
                    self.git("ls-remote", "--refs", "origin", "refs/tags/release-request-*"), ""
                )
            finally:
                if not child_stopped and pids.exists():
                    _, codex_pid = map(int, pids.read_text().split())
                    try:
                        os.killpg(codex_pid, signal.SIGKILL)
                    except ProcessLookupError:
                        pass
                if process.poll() is None:
                    os.killpg(process.pid, signal.SIGKILL)

    def test_publish_retry_and_failed_history_write(self):
        reviewed = "Reviewed release text.\n" * 200
        self.put("plans/research/v2.0.0-release-notes.md", reviewed)
        target = self.commit("Review notes")
        remote = self.remote()
        version = "v2.0.0"
        dist = self.work / "dist"
        dist.mkdir()
        filenames = [
            f"jailbox-{tag}-{target}.tar.gz"
            for target in ("linux-amd64", "linux-arm64", "darwin-amd64", "darwin-arm64")
            for tag in (version, "latest")
        ]
        filenames.append("install.sh")
        checksums = []
        for name in filenames:
            data = name.encode("ascii")
            (dist / name).write_bytes(data)
            checksums.append(f"{hashlib.sha256(data).hexdigest()}  {name}\n")
        (dist / "SHA256SUMS").write_text("".join(checksums))
        assets = publication.release_assets(version, dist)

        def create_tag(tag, commit):
            self.git("--git-dir", str(remote), "update-ref", f"refs/tags/{tag}", commit)

        repo = "repos/example/repo"
        github = GitHubRelease(repo, create_tag)
        with patch.object(publication, "gh_api", github.api):
            first = self.render(target, "--verified", **OBSERVED)
            with self.assertRaises(subprocess.CalledProcessError):
                publication.publish(repo, version, target, first, assets)
            self.assertEqual(github.tags, {})
            self.assertEqual(github.published, [])
            self.assertEqual(len(github.releases), 1)

            run = dict(OBSERVED, TEST_RUN_URL=OBSERVED["TEST_RUN_URL"].removesuffix("2") + "3")
            second = self.render(target, "--verified", **run)
            github.fail_upload = False
            publication.publish(repo, version, target, second, assets)
            self.assertEqual(github.published, [2])
            self.assertEqual(list(github.releases), [2])
            self.assertEqual(github.releases[2]["body"], second)
            self.assertIn(reviewed, second)
            self.assertNotIn(OBSERVED["TEST_RUN_URL"], github.releases[2]["body"])

        failed = self.run_cmd(
            "python3",
            "scripts/record_compatibility.py",
            version,
            check=False,
            TESTED_COMMIT=target,
            **run,
        )
        self.assertNotEqual(failed.returncode, 0)
        self.assertIn("could not fetch the compatibility branch", failed.stderr)
        self.assertEqual(
            self.git("--git-dir", str(remote), "rev-parse", f"refs/tags/{version}"), target
        )
        self.assertEqual(github.published, [2])


if __name__ == "__main__":
    unittest.main()
