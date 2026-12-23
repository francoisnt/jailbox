"""Full-system relay assertions previously owned by the headless runtime gate."""

import hashlib
import json
import os
from pathlib import Path
import re
import stat
import sys

from relay_fixture import FIXTURES, FixtureError, directory, write_file


REF_FORMAT = "%(refname) %(objectname)"
HIDDEN = ("relay-hidden-file", "relay-hidden-dir", "relay-hidden-absent")
SNAPSHOT_SCRIPT = (FIXTURES / "sandbox-snapshot.sh").read_text()
HOME_MARKER_SCRIPT = (FIXTURES / "home-marker.sh").read_text()


def require(condition, message):
    if not condition:
        raise FixtureError(message)


def refused(result, message):
    require(
        0 < result.returncode < 255,
        "expected a refusal, not success, interruption or an ambiguous SSH failure",
    )
    require(
        message and message in result.stdout + result.stderr, f"refusal did not report {message!r}"
    )


def worktree_snapshot(project):
    """Capture actual host file bytes, modes and names, including ignored files."""
    entries = []

    def unreadable(error):
        raise error

    for root, dirs, files in os.walk(project, onerror=unreadable):
        base = Path(root)
        if base == project and ".git" in dirs:
            dirs.remove(".git")
        dirs.sort()
        for name in sorted(dirs + files):
            path = base / name
            if path == project / ".git":
                continue
            mode = path.lstat().st_mode
            if stat.S_ISLNK(mode):
                contents = os.readlink(path)
            elif stat.S_ISREG(mode):
                contents = hashlib.sha256(path.read_bytes()).hexdigest()
            else:
                contents = ""
            entries.append((str(path.relative_to(project)), mode, contents))
    return tuple(entries)


def host_snapshot(fixture, project, ignore_review=False):
    env = dict(fixture.env, GIT_OPTIONAL_LOCKS="0")

    def git(*args):
        return fixture.git(*args, cwd=project, env=env).stdout

    refs = git("for-each-ref", f"--format={REF_FORMAT}").splitlines()
    remotes = git("remote", "-v").splitlines()
    if ignore_review:
        refs = [line for line in refs if not line.startswith("refs/remotes/jailbox/")]
        remotes = [line for line in remotes if not line.startswith("jailbox\t")]
    exclude = project / ".git/info/exclude"
    return {
        "branch": git("symbolic-ref", "HEAD"),
        "HEAD": git("rev-parse", "HEAD"),
        "refs": refs,
        "index": git("ls-files", "--stage"),
        "status": git("status", "--porcelain=v1", "--untracked-files=all"),
        "remotes": remotes,
        "worktree": worktree_snapshot(project),
        "excludes": exclude.read_bytes() if exclude.exists() else None,
    }


def same_host(before, after):
    changed = [field for field in before if before[field] != after[field]]
    require(not changed, f"host repository changed: {', '.join(changed)}")


class RelayCase:
    def __init__(self, fixture, project, remote):
        self.fixture = fixture
        self.project = project
        self.remote = remote
        self.repositories = [remote]
        self.env = fixture.project_config()

    def host(self, *args, **kwargs):
        return self.fixture.git(*args, cwd=self.project, **kwargs)

    def cli(self, *args, **kwargs):
        return self.fixture.jailbox(self.project, *args, env=self.env, **kwargs)

    def sandbox(self, *args, **kwargs):
        return self.cli("exec", *args, **kwargs)

    def shell(self, script, **kwargs):
        return self.sandbox("sh", "-c", script, **kwargs)

    def git(self, *args, **kwargs):
        return self.sandbox("git", *args, **kwargs)

    def configure_author(self):
        self.shell(
            "git config --local user.name 'Sandbox Fixture' && git config --local user.email sandbox@example.invalid"
        )

    def check_author(self, name, email):
        require(
            self.value("git", "log", "-1", "--format=%an <%ae>|%cn <%ce>")
            == f"{name} <{email}>|{name} <{email}>",
            "commit author or committer differs from the selected identity",
        )

    def value(self, *args):
        return self.sandbox(*args).stdout.strip()

    def git_series(self, image):
        version = self.value("git", "--version")
        self.fixture.log(f"{image} sandbox: {version}")
        match = re.match(r"git version (\d+)\.(\d+)(?:\.|\s|$)", version)
        require(match is not None, f"could not parse sandbox Git version {version!r}")
        return tuple(map(int, match.groups()))

    def server_refs(self):
        return tuple(
            self.fixture.server_git(repo, "for-each-ref", f"--format={REF_FORMAT}").stdout
            for repo in self.repositories
        )

    def server_tip(self, branch):
        return self.fixture.server_git(
            self.remote, "rev-parse", "--verify", f"refs/heads/{branch}"
        ).stdout.strip()

    def host_state(self, ignore_review=False):
        return host_snapshot(self.fixture, self.project, ignore_review)

    def sandbox_state(self):
        return self.fixture.case(
            "sandbox checkout snapshot",
            lambda: self.sandbox("bash", "-euo", "pipefail", "-c", SNAPSHOT_SCRIPT).stdout,
        )

    def container_state(self):
        if not self.fixture.exists("container", self.container):
            return None
        return self.fixture.podman(
            "container", "inspect", self.container, "--format", "{{.Id}} {{.State.Status}}"
        ).stdout.strip()

    def inventory(self):
        resources = next(
            items for project, items in self.fixture.projects if project == self.project
        )
        return tuple(
            (kind, name, self.fixture.exists(kind, name)) for kind, name in resources
        ), self.container_state()

    def refuse_sandbox(self, args, message):
        host, remote, sandbox = self.host_state(), self.server_refs(), self.sandbox_state()
        result = self.sandbox(*args, check=False, timeout=45)
        refused(result, message)
        same_host(host, self.host_state())
        require(self.server_refs() == remote, "refused command changed server refs")
        require(self.sandbox_state() == sandbox, "refused command changed sandbox checkout")
        return result

    def refuse_launch(self, command, message):
        host, remote, inventory = self.host_state(), self.server_refs(), self.inventory()
        result = self.cli(command, check=False)
        refused(result, message)
        same_host(host, self.host_state())
        require(self.server_refs() == remote, "refused launch changed server refs")
        require(
            self.inventory() == inventory,
            "refused launch changed the sandbox inventory or identity",
        )
        return result

    def review_fetch(self, *options):
        host, remote, sandbox = (
            self.host_state(ignore_review=True),
            self.server_refs(),
            self.sandbox_state(),
        )
        result = self.host("fetch", *options, "jailbox", audit=self.fixture.audit_auth)
        same_host(host, self.host_state(ignore_review=True))
        require(self.server_refs() == remote, "host review fetch changed upstream refs")
        require(self.sandbox_state() == sandbox, "host review fetch changed the sandbox checkout")
        return result.stdout + result.stderr

    def review_tip(self, branch):
        return self.host("rev-parse", "--verify", f"refs/remotes/jailbox/{branch}").stdout.strip()

    def absent_review(self, branch):
        refs = self.host(
            "for-each-ref", "--format=%(refname)", "refs/remotes/jailbox/"
        ).stdout.splitlines()
        require(
            f"refs/remotes/jailbox/{branch}" not in refs, f"excluded branch {branch} was served"
        )


class RetainedRelay(RelayCase):
    def __init__(self, fixture):
        super().__init__(
            fixture, fixture.new_project("retained"), fixture.new_server_repository("retained")
        )
        self.other = fixture.new_server_repository("retained-other", "https")
        self.repositories.append(self.other)
        hidden = {f"HIDDEN_PATHS_{index}": name for index, name in enumerate(HIDDEN)}
        self.update = fixture.project_config(
            **hidden,
            READONLY_PATHS_0="protected",
            READONLY_PATHS_1="protected-dir",
            REVIEW_REQUIRED_PATHS_0="review-file",
        )
        self.direct = dict(self.update, JAILBOX_CONFIG_HOME_SETUP_SCRIPT="relay-setup/home.sh")
        self.hold = fixture.project_config(
            **hidden,
            GIT_RELAY="hold",
            READONLY_PATHS_0="protected",
            WRITABLE_PATHS_0="lane",
            HOME_SETUP_SCRIPT="relay-tracked-setup/home.sh",
            SETUP_INPUT_SCRIPT="relay-setup/identity.sh",
        )
        self.env = self.direct
        self.exclude = self.project / ".git/info/exclude"

    def hidden_refusal(self):
        saved = self.exclude.read_text()
        write_file(self.exclude, "")
        try:
            for command in ("up", "validate"):
                self.refuse_launch(command, "not ignored by Git")
        finally:
            failed = sys.exc_info()[0] is not None
            try:
                write_file(self.exclude, saved)
            except OSError as error:
                if not failed:
                    raise
                self.fixture.log(f"Could not restore fixture excludes: {error}")

    def launch(self):
        for name in (
            "protected-dir",
            "lane",
            "relay-hidden-dir",
            "relay-tracked-setup",
            "relay-setup",
        ):
            directory(self.project / name, 0o755)
        for name, content in {
            "protected": "host policy\n",
            "protected-dir/file": "original\n",
            "review-file": "review baseline\n",
            "lane/work": "base\n",
            "staged.txt": "committed staged\n",
            "unstaged.txt": "committed unstaged\n",
            "relay-hidden-file": "hidden file fixture\n",
            "relay-hidden-dir/marker": "hidden directory fixture\n",
        }.items():
            write_file(self.project / name, content, 0o644)
        self.exclude.parent.mkdir(mode=0o700, exist_ok=True)
        self.exclude.parent.chmod(0o700)
        write_file(self.exclude, "relay-hidden-file\nrelay-hidden-dir/\nrelay-hidden-absent\n")
        self.tracked_setup = self.project / "relay-tracked-setup/home.sh"
        write_file(self.tracked_setup, HOME_MARKER_SCRIPT, 0o755)
        self.host("add", "-A")
        self.host("commit", "-qm", "fixture")
        self.host("remote", "add", "origin", self.remote.url)
        self.host("remote", "add", "obsolete", self.remote.url)
        self.host("remote", "add", "other", self.other.url)
        self.host("push", "-q", "-u", "origin", "main")
        self.host("push", "-q", "other", "main")
        write_file(self.project / "host-only", "uncommitted host work\n", 0o644)
        write_file(self.project / "staged.txt", "staged host change\n", 0o644)
        self.host("add", "staged.txt")
        write_file(self.project / "unstaged.txt", "unstaged host change\n", 0o644)
        write_file(
            self.project / "relay-setup/home.sh",
            HOME_MARKER_SCRIPT.replace("committed-input", "host-input"),
            0o755,
        )

        self.container = self.fixture.register_project(self.project)
        self.hidden_refusal()  # First launch must refuse unjustified hidden names.
        host, remote = self.host_state(ignore_review=True), self.server_refs()
        result = self.cli("up", timeout=600)
        require(
            "Only committed work is copied" in result.stdout + result.stderr,
            "missing clone separation notice",
        )
        same_host(host, self.host_state(ignore_review=True))
        require(self.server_refs() == remote, "launch changed upstream refs")
        require(
            self.value("git", "config", "--local", "--get", "remote.origin.url")
            == "ext::/usr/local/lib/jailbox/jailbox-container dev git origin %S",
            "origin is not relayed",
        )
        self.git("config", "--local", "--get", "remote.obsolete.url")
        require(self.git_series("Debian") < (2, 54), "Debian fixture needs Git older than 2.54")
        hooks = self.git(
            "config", "--local", "--get-regexp", r"^hook[.]jailbox-path-permissions", check=False
        )
        require(
            hooks.returncode == 1 and not (hooks.stdout or hooks.stderr),
            "older Git should have no jailbox permission hook configured",
        )
        self.git("remote", "add", "personal", "/tmp/personal.git")
        self.shell("test ! -e host-only && test ! -e relay-setup/home.sh")
        require(
            self.value("cat", "staged.txt") == "committed staged",
            "sandbox received staged host work",
        )
        require(
            self.value("cat", "unstaged.txt") == "committed unstaged",
            "sandbox received unstaged host work",
        )
        require(
            self.shell('cat "$HOME/relay-marker"').stdout == "host-input",
            "untracked host setup was not run",
        )
        self.refuse_sandbox(("sh", "-c", "printf x >> protected"), "Permission denied")
        self.shell(
            "test ! -e relay-hidden-file && test ! -e relay-hidden-dir && test ! -e relay-hidden-absent"
        )
        self.shell(
            "printf clone > relay-hidden-file && mkdir relay-hidden-dir && "
            "printf clone > relay-hidden-dir/marker && printf local > relay-hidden-absent"
        )
        require(
            self.value("cat", "relay-hidden-file") == "clone",
            "hidden file name was not writable in the clone",
        )
        require(
            self.value("cat", "relay-hidden-dir/marker") == "clone",
            "hidden directory name was not writable in the clone",
        )
        self.assert_hidden_host()
        self.sandbox("rm", "--", "relay-hidden-file", "relay-hidden-dir/marker")
        self.sandbox("rmdir", "relay-hidden-dir")

    def assert_hidden_host(self):
        require(
            not (self.project / "relay-hidden-absent").exists(),
            "sandbox wrote the absent hidden host path",
        )
        require(
            (self.project / "relay-hidden-file").read_text() == "hidden file fixture\n",
            "hidden host file changed",
        )
        require(
            (self.project / "relay-hidden-dir/marker").read_text() == "hidden directory fixture\n",
            "hidden host directory changed",
        )

    def transfer_and_review(self):
        host = self.host_state()
        self.git("fetch", "-q", "origin")
        self.git("checkout", "-q", "-b", "relay")
        self.shell(
            "dd if=/dev/urandom of=work bs=1048576 count=4 status=none && git add work && git commit -qm work"
        )
        self.check_author("Agent", "agent@example.invalid")
        self.git("push", "-q", "-u", "origin", "relay", timeout=120)
        sent = self.sandbox("cat", "work", binary=True).stdout
        published = self.fixture.server_git(
            self.remote, "show", "refs/heads/relay:work", binary=True
        ).stdout
        require(len(sent) == 4 * 1048576 and sent == published, "large sandbox/server blob differs")
        self.git("fetch", "-q", "origin")
        tip = self.value("git", "rev-parse", "HEAD")
        require(self.server_tip("relay") == tip, "server relay ref differs from sandbox HEAD")
        same_host(host, self.host_state())
        require(
            not any(line.startswith("refs/remotes/origin/relay ") for line in host["refs"]),
            "host gained a tracking branch through sandbox transfer",
        )

        # Preserve the original read-only publication test independently of
        # local permission enforcement: the relay must also check the commit's contents.
        blob = self.shell("printf 'changed\\n' | git hash-object -w --stdin").stdout.strip()
        self.git("update-index", "--cacheinfo", f"100644,{blob},protected")
        self.git("commit", "-qm", "protected change")
        self.refuse_sandbox(("git", "push", "origin", "relay"), "read-only path")
        require(self.server_tip("relay") == tip, "read-only push changed existing server ref")
        self.git("reset", "-q", "--soft", "HEAD~1")
        self.git("reset", "-q")
        self.review_fetch()
        require(
            self.review_tip("relay") == tip, "host review did not fetch the checked relay branch"
        )
        require(
            self.host("symbolic-ref", "HEAD").stdout.strip() == "refs/heads/main",
            "host changed branches",
        )

        self.git("switch", "-c", "review-work")
        self.shell("printf reviewed > review-file && git add review-file && git commit -qm review")
        self.refuse_sandbox(("git", "push", "origin", "review-work"), "review-required path")
        diagnostic = self.review_fetch()
        require(
            'not serving branch "review-work"' in diagnostic
            and 'review-required path "review-file"' in diagnostic,
            "review fetch did not report the withheld review-required file",
        )
        self.absent_review("review-work")
        prepared = json.loads(self.cli("review-prepare", "review-work").stdout)
        review_tip = self.value("git", "rev-parse", "HEAD")
        require(prepared["candidate"] == review_tip, "review did not prepare the exact sandbox tip")
        approval = self.cli("review-apply", "review-work", review_tip, prepared["token"])
        require(json.loads(approval.stdout)["result"] == "applied", approval.stdout)
        self.review_fetch()
        require(
            self.review_tip("review-work") == review_tip, "host could not fetch the approved tip"
        )
        self.host("push", "origin", f"{review_tip}:refs/heads/reviewed")
        require(
            self.server_tip("reviewed") == review_tip, "host did not publish the exact reviewed tip"
        )
        self.git("push", "other", "review-work")

        self.git("switch", "relay")
        self.git("switch", "-c", "hidden-work")
        self.git("add", "-f", "relay-hidden-absent")
        self.git("commit", "-qm", "hidden-work")
        self.refuse_sandbox(
            ("git", "push", "origin", "hidden-work"), 'hidden path "relay-hidden-absent"'
        )
        diagnostic = self.review_fetch()
        require(
            'not serving branch "hidden-work"' in diagnostic
            and "relay-hidden-absent" in diagnostic,
            "host review did not report excluded hidden branch",
        )
        self.absent_review("hidden-work")
        self.git("switch", "relay")
        self.shell("printf local > relay-hidden-absent")
        self.assert_hidden_host()

    def reuse_and_resume(self):
        self.shell("printf kept > uncommitted")
        state = self.container_state()
        require(state is not None and state.endswith(" running"), "sandbox is not running")
        identity = state.split()[0]
        before = self.sandbox_state()
        self.hidden_refusal()
        require(self.sandbox_state() == before, "refused reuse changed clone work")
        self.cli("up")
        require(self.container_state() == state, "running reuse replaced the container")
        require(self.sandbox_state() == before, "running reuse changed the retained clone")
        require(self.value("cat", "uncommitted") == "kept", "reuse lost uncommitted work")
        self.git("fetch", "-q", "origin")
        before = self.sandbox_state()
        self.fixture.podman("stop", self.container)
        stopped = self.container_state()
        require(
            stopped is not None
            and stopped.split()[0] == identity
            and not stopped.endswith(" running"),
            "external stop did not retain the container",
        )
        self.hidden_refusal()
        require(
            self.container_state() == stopped, "refused resume changed container identity or state"
        )
        self.cli("up")
        require(self.container_state() == state, "resume replaced the retained container")
        require(self.sandbox_state() == before, "resume changed the retained clone")
        require(self.value("cat", "uncommitted") == "kept", "resume lost uncommitted work")
        self.git("fetch", "-q", "origin")
        self.saved_heads = self.git("for-each-ref", f"--format={REF_FORMAT}", "refs/heads/").stdout
        self.saved_tip = self.value("git", "rev-parse", "HEAD")
        self.cli("stop")
        host, remote = self.host_state(ignore_review=True), self.server_refs()
        result = self.host("fetch", "jailbox", audit=self.fixture.audit_auth)
        require(
            "Sandbox stopped" in result.stdout + result.stderr,
            "stopped review fetch omitted its notice",
        )
        same_host(host, self.host_state(ignore_review=True))
        require(self.server_refs() == remote, "stopped review fetch changed upstream refs")
        require(
            self.review_tip("relay") == self.server_tip("relay"),
            "stopped review lost last checked relay branch",
        )

    def hold_and_trusted_setup(self):
        self.host("remote", "rename", "obsolete", "replacement")
        write_file(
            self.tracked_setup,
            HOME_MARKER_SCRIPT.replace("committed-input", "changed-host-input"),
            0o755,
        )
        write_file(
            self.project / "relay-setup/identity.sh",
            "#!/bin/sh\nprintf '%s\\n' 'Chosen $User' 'chosen@example.invalid'\n",
            0o755,
        )
        self.env = self.hold
        self.cli("up", timeout=600)
        require(
            "obsolete" not in self.git("remote").stdout.splitlines(),
            "obsolete relay remote remained",
        )
        require(
            self.value("git", "config", "--local", "--get", "remote.replacement.url")
            == "ext::/usr/local/lib/jailbox/jailbox-container dev git replacement %S",
            "replacement remote is not relayed",
        )
        require(
            self.value("git", "config", "--local", "--get", "remote.personal.url")
            == "/tmp/personal.git",
            "personal sandbox remote was lost",
        )
        require(
            self.value("git", "config", "--local", "--get", "branch.relay.remote") == "origin",
            "branch tracking was lost",
        )
        require(
            self.value("git", "config", "--local", "--get", "branch.relay.merge")
            == "refs/heads/relay",
            "tracked branch was changed",
        )
        require(self.value("cat", "uncommitted") == "kept", "relaunch lost clone work")
        require(
            self.value("git", "rev-parse", "HEAD") == self.saved_tip
            and self.git("for-each-ref", f"--format={REF_FORMAT}", "refs/heads/").stdout
            == self.saved_heads,
            "stop and relaunch lost branches or commits",
        )
        self.shell(
            "test ! -e relay-hidden-file && test ! -e relay-hidden-dir && test -f relay-hidden-absent"
        )
        self.shell("mkdir relay-hidden-dir && rmdir relay-hidden-dir")
        require(
            self.shell('cat "$HOME/relay-marker"').stdout == "changed-host-input",
            "changed tracked host setup did not run",
        )
        self.refuse_sandbox(
            ("sh", "-c", "printf x >> relay-tracked-setup/home.sh"), "Permission denied"
        )
        require(
            self.sandbox("cat", "relay-tracked-setup/home.sh").stdout == HOME_MARKER_SCRIPT,
            "clone received changed host setup instead of committed version",
        )
        require(
            not self.git("status", "--porcelain", "--", "relay-tracked-setup/home.sh").stdout,
            "sandbox setup script has uncommitted changes",
        )
        require(
            self.host("show", "HEAD:relay-tracked-setup/home.sh").stdout == HOME_MARKER_SCRIPT,
            "host committed setup changed",
        )
        require(
            "changed-host-input" in self.tracked_setup.read_text(),
            "host working setup was overwritten",
        )
        self.shell("test ! -e host-only")
        self.shell("printf lane-work > lane/work && git add lane/work && git commit -qm lane-work")
        self.refuse_sandbox(("sh", "-c", "printf x >> unstaged.txt"), "Permission denied")
        self.check_author("Chosen $User", "chosen@example.invalid")
        held = self.value("git", "rev-parse", "HEAD")
        self.refuse_sandbox(
            ("git", "push", "origin", "relay:refs/heads/held"),
            "GIT_RELAY=hold refuses pushes to host remotes; fetch the jailbox remote",
        )
        self.git("fetch", "-q", "origin")
        self.cli("stop")

        self.env = dict(self.hold, JAILBOX_CONFIG_GIT_RELAY="direct")
        self.cli("up", timeout=600)
        require(self.value("git", "rev-parse", "HEAD") == held, "direct relaunch lost held work")
        require(self.value("cat", "uncommitted") == "kept", "direct relaunch lost clone work")
        host = self.host_state()
        self.git("push", "origin", "relay:refs/heads/held")
        require(self.server_tip("held") == held, "direct relaunch did not publish held work")
        same_host(host, self.host_state())
        self.cli("stop")

    def advisory_permissions(self):
        self.env = self.update
        write_file(self.project / "protected", "updated upstream\n", 0o644)
        write_file(self.project / "protected-dir/file", "updated upstream directory\n", 0o644)
        # Commit only these paths: the earlier staged/unstaged host work must
        # remain outside the sandbox and outside this upstream update.
        self.host(
            "commit", "--only", "-qm", "upstream update", "--", "protected", "protected-dir/file"
        )
        require(
            self.host("show", "HEAD:staged.txt").stdout == "committed staged\n",
            "upstream update included staged fixture work",
        )
        require(
            self.host("diff", "--cached", "--name-only").stdout.strip() == "staged.txt",
            "upstream update lost staged fixture work",
        )
        self.host("push", "origin", "main")
        self.cli("up", timeout=600)
        self.configure_author()
        rules = self.value("cat", "/run/jailbox/path-policy.txt")
        require("Agents: Do not edit protected files" in rules, "agent instruction missing")
        require("Git relay: direct" in rules, "relay mode missing from rules")
        require(
            f"Host commit: {self.host('rev-parse', 'HEAD').stdout.strip()}" in rules,
            "recorded host commit missing from rules",
        )
        self.refuse_sandbox(
            ("chmod", "u+w", "/run/jailbox/path-policy.txt"), "Read-only file system"
        )
        self.shell(
            "test ! -e relay-hidden-file && test ! -e relay-hidden-dir && mkdir relay-hidden-dir && rmdir relay-hidden-dir"
        )
        self.git("switch", "main")
        self.git("pull", "--ff-only", "origin", "main")
        require(
            self.value("cat", "protected") == "updated upstream",
            "advisory pull did not update protected file",
        )
        require(
            self.value("cat", "protected-dir/file") == "updated upstream directory",
            "advisory pull did not update protected directory",
        )
        self.git("checkout", "HEAD~1", "--", "protected", "protected-dir")
        require(
            self.value("cat", "protected") == "host policy",
            "advisory checkout did not restore previous protected file",
        )
        require(
            self.value("cat", "protected-dir/file") == "original",
            "advisory checkout did not restore previous protected directory",
        )
        self.git("reset", "--hard", "HEAD")
        self.shell("chmod u+w protected && printf stash-work > protected")
        self.git("stash", "push", "--", "protected")
        self.git("stash", "pop")
        require(self.value("cat", "protected") == "stash-work", "stash lost protected work")
        self.git("restore", "--", "protected")
        self.git("switch", "-c", "advisory-rebase", "HEAD~1")
        self.shell(
            "printf rebase > lane/rebase-file && git add lane/rebase-file && git commit -qm rebase"
        )
        self.git("rebase", "main")
        self.git("merge-base", "--is-ancestor", "main", "HEAD")
        require(self.value("cat", "lane/rebase-file") == "rebase", "advisory rebase lost lane work")
        self.git("switch", "-c", "advisory-merge", "main~1")
        self.shell(
            "printf merge > lane/merge-file && git add lane/merge-file && git commit -qm merge"
        )
        self.git("merge", "--no-edit", "main")
        self.git("merge-base", "--is-ancestor", "main", "HEAD")
        require(self.value("cat", "lane/merge-file") == "merge", "advisory merge lost lane work")
        self.git("switch", "main")
        self.git("switch", "-c", "advisory-review")
        self.shell(
            "printf advisory-review > review-file && git add review-file && git commit -qm review"
        )
        self.refuse_sandbox(("git", "push", "origin", "advisory-review"), "review-required path")
        self.git("switch", "main")
        self.git("switch", "-c", "advisory-protected")
        self.shell(
            "chmod u+w protected && printf advisory-edit > protected && git add protected && git commit -qm protected-edit"
        )
        self.refuse_sandbox(
            ("git", "push", "origin", "advisory-protected"), "/run/jailbox/path-policy.txt"
        )
        self.host("fetch", "origin")
        diagnostic = self.review_fetch()
        require(
            'review-required path "review-file"' in diagnostic,
            "advisory review diagnostic missing",
        )
        require(
            'not serving branch "advisory-protected"' in diagnostic
            and 'read-only path "protected"' in diagnostic,
            "advisory protected branch was not reported",
        )
        self.absent_review("advisory-review")
        self.absent_review("advisory-protected")

        self.git("switch", "main")
        self.shell("chmod u+w protected && chmod u-w lane/work")
        self.cli("up", timeout=600)
        self.shell("test ! -w protected && test -w lane/work")
        require(
            self.value("cat", "/run/jailbox/path-policy.txt") == rules,
            "running reuse rewrote the launch rules",
        )
        self.cli("stop")
        self.cli("up", timeout=600)
        require(
            self.value("cat", "protected") == "updated upstream",
            "normal relaunch lost updated protected file",
        )
        require(
            self.value("cat", "protected-dir/file") == "updated upstream directory",
            "normal relaunch lost updated protected directory",
        )
        self.refuse_sandbox(("sh", "-c", "printf x >> protected"), "Permission denied")
        self.refuse_sandbox(("sh", "-c", "printf x >> protected-dir/file"), "Permission denied")
        self.cli("stop")
        self.assert_hidden_host()

    def clean(self):
        host, remote = self.host_state(ignore_review=True), self.server_refs()
        result = self.cli("--clean")
        require("permanently deletes" in result.stdout + result.stderr, "clean omitted its warning")
        require(
            "jailbox" not in self.host("remote").stdout.splitlines(), "clean left the review remote"
        )
        require(
            not self.host("for-each-ref", "refs/remotes/jailbox/").stdout,
            "clean left review tracking refs",
        )
        require(self.cli("status").stdout.strip() == "absent", "clean left sandbox resources")
        inventory, container = self.inventory()
        require(
            container is None and not any(exists for _, _, exists in inventory),
            "clean left an exact project resource",
        )
        same_host(host, self.host_state(ignore_review=True))
        require(self.server_refs() == remote, "clean changed server refs")

        self.host("switch", "-c", "fresh-base")
        write_file(self.project / "fresh-base-marker", "fresh host branch\n", 0o644)
        self.host("add", "fresh-base-marker")
        self.host("commit", "--only", "-qm", "fresh base", "--", "fresh-base-marker")
        fresh = self.host("rev-parse", "HEAD").stdout.strip()
        self.cli("up", timeout=600)
        require(
            self.value("git", "symbolic-ref", "HEAD") == "refs/heads/fresh-base"
            and self.value("git", "rev-parse", "HEAD") == fresh,
            "clean relaunch did not clone current host branch",
        )
        require(
            self.value("cat", "fresh-base-marker") == "fresh host branch",
            "fresh clone lacks host branch contents",
        )
        self.shell("test ! -e uncommitted && test ! -e relay-hidden-absent")
        require(
            "refs/heads/relay"
            not in self.git(
                "for-each-ref", "--format=%(refname)", "refs/heads/"
            ).stdout.splitlines(),
            "clean relaunch retained an old sandbox branch",
        )
        self.review_fetch()
        require(self.review_tip("fresh-base") == fresh, "fresh clone lacks a working review remote")
        self.cli("stop")
        self.cli("--clean")


def exercise_retained(fixture):
    case = RetainedRelay(fixture)
    for name, action in (
        ("clone separation and untracked trusted launch inputs", case.launch),
        ("large transfer and checked host review", case.transfer_and_review),
        ("hidden path revalidation, reuse and external-stop resume", case.reuse_and_resume),
        (
            "tracked launch inputs, remote refresh, writable lanes and hold",
            case.hold_and_trusted_setup,
        ),
        ("advisory permissions, Git operations and retained work", case.advisory_permissions),
        ("clean removes review registration and project state", case.clean),
    ):
        fixture.case(name, action)
