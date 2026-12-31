"""Transport, remote, review and lifecycle contracts of the installed relay."""

import base64
from contextlib import contextmanager
import json
from pathlib import Path
import shlex
import shutil
import sys

from relay_fixture import DEV_IMAGE, ROOT, write_file
from relay_retained import REF_FORMAT, RelayCase, refused, require, same_host


def tip(fixture, repo, ref):
    return fixture.server_git(repo, "rev-parse", "--verify", ref).stdout.strip()


def advance(fixture, repo, name, branch="main"):
    """Independent publisher: never update the checkout jailbox launched from."""
    project = fixture.root / f"publisher-{name}"
    fixture.git("clone", "--branch", branch, repo.url, project)
    write_file(project / name, f"upstream {name}\n", 0o644)
    fixture.git("add", name, cwd=project)
    fixture.git("commit", "-qm", name, cwd=project)
    fixture.git("push", "origin", branch, cwd=project)
    return fixture.git("rev-parse", "HEAD", cwd=project).stdout.strip()


def seed_case(fixture, name, transport="ssh"):
    case = RelayCase(
        fixture, fixture.new_project(name), fixture.new_server_repository(name, transport)
    )
    write_file(case.project / "README", "fixture baseline\n", 0o644)
    case.host("add", "README")
    case.host("commit", "-qm", "baseline")
    case.host("remote", "add", "origin", case.remote.url)
    case.host("push", "-u", "origin", "main")
    case.container = fixture.register_project(case.project)
    return case


def unchanged(case, host, refs):
    same_host(host, case.host_state())
    require(case.server_refs() == refs, "unexpected server ref change")


def assert_ref_update(case, before, repository, ref, value):
    expected = [dict(line.split(" ", 1) for line in listing.splitlines()) for listing in before]
    index = case.repositories.index(repository)
    if value is None:
        require(ref in expected[index], "expected to delete an existing ref")
        del expected[index][ref]
    else:
        expected[index][ref] = value
    actual = [
        dict(line.split(" ", 1) for line in listing.splitlines()) for listing in case.server_refs()
    ]
    require(actual == expected, f"server refs did not match the expected update of {ref}")


def check_auth_refusal(case, name, repo):
    result = case.refuse_sandbox(("git", "fetch", name), f"could not fetch from host remote {name}")
    output = (result.stdout + result.stderr).lower()
    for forbidden in (
        repo.url.lower(),
        "127.0.0.1:",
        "permission denied",
        "authentication failed",
        "could not read username",
        "unable to get password",
        "terminal prompts",
        "password:",
        "password for",
        "username for",
        "enter passphrase",
        "host key verification failed",
    ):
        require(
            forbidden not in output, "relay exposed private authentication diagnostics or prompted"
        )


def check_transfer_cleanup(project_state):
    # Check what remains, so renaming a temporary record cannot hide a leak.
    sessions = list((project_state / "ssh-generation").glob("git-relay-*"))
    require(len(sessions) == 1, "expected one active host relay session")
    entries = {path.name for path in sessions[0].iterdir()}
    required = {"scope.json", "remotes"}
    bindings = {
        f"{mirror.name}.binding"
        for mirror in (project_state / "git-relay").glob("mirror-*")
        if mirror.is_dir()
    }
    require(required <= entries, "incomplete host relay session")
    require(entries <= required | bindings, "completed transfer left a private operation record")


def check_isolation(case):
    case.fixture.case("relay isolation", lambda: inspect_isolation(case))


def inspect_isolation(case):
    fixture = case.fixture
    # These observations are deliberately limited to the disposable sandbox.
    # No credential values are supplied to the observer as command arguments.
    for command in (
        ("env",),
        ("ps", "-e", "-ww", "-o", "pid,args"),
        ("cat", "/proc/self/mountinfo"),
    ):
        fixture.check_auth_output(case.sandbox(*command).stdout)
    config = case.git("config", "--list").stdout.lower()
    for setting in ("core.sshcommand=", "credential.helper=", "http.sslcainfo="):
        require(
            setting not in config, "host authentication setting exists in sandbox Git configuration"
        )
    require(
        all(repo.url.lower() not in config for repo in case.repositories),
        "sandbox Git configuration contains a host remote address",
    )
    case.sandbox("test", "!", "-e", fixture.root)
    case.shell(
        'for path in "$HOME/.git-credentials" "$HOME/.config/git/credentials" "$HOME/.ssh/id_ed25519" '
        '"$HOME/.ssh/id_rsa" "$HOME/.ssh/config"; do test ! -e "$path" && test ! -L "$path" || exit 1; done'
    )
    state = fixture.root / "state" / "jailbox" / "projects"
    mirrors = [path for path in state.rglob("mirror-*") if path.is_dir()]
    require(bool(mirrors), "no private relay mirror was found")
    for path in mirrors:
        case.sandbox("test", "!", "-e", path)
    check_transfer_cleanup(state / case.container.rsplit("-", 1)[1])
    fixture.check_product_logs()


@contextmanager
def reject_push(fixture, repo):
    server = fixture.server_name(repo.transport)
    marker = "/srv/git/reject-push"
    fixture.podman("exec", server, "touch", marker)
    try:
        yield
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            fixture.podman("exec", server, "rm", "--", marker)
        except Exception as error:
            if not failed:
                raise
            fixture.log(f"Could not clear fixture rejection switch: {error}")


def exercise_transports(fixture, project, repositories):
    case = RelayCase(fixture, project, repositories[0])
    case.repositories = list(repositories)
    case.container = fixture.register_project(project)
    case.env = fixture.project_config(EGRESS_ALLOW_0="relay-fixture.invalid")
    case.cli("up", timeout=600)
    case.configure_author()
    host = case.host_state()
    for repo, name in zip(repositories, ("origin", "https-fixture")):

        def transport():
            branch = f"transport-{repo.transport}"
            upstream = advance(fixture, repo, branch)
            require(
                tip(fixture, repo, "refs/heads/main") == upstream,
                "independent publisher did not advance main",
            )
            refs = case.server_refs()
            case.git("switch", "-c", branch, "main")
            case.git("fetch", name)
            require(
                case.value("git", "rev-parse", f"refs/remotes/{name}/main") == upstream,
                "fetch missed server tip",
            )
            case.git("pull", "--ff-only", name, "main")
            require(case.value("git", "rev-parse", "HEAD") == upstream, "pull missed server tip")
            require(
                case.value("cat", branch) == f"upstream {branch}",
                "pull did not update the worktree",
            )
            unchanged(case, host, refs)
            case.git("commit", "--allow-empty", "-qm", branch)
            published = case.value("git", "rev-parse", "HEAD")
            case.git("push", "-u", name, branch)
            assert_ref_update(case, refs, repo, f"refs/heads/{branch}", published)
            require(
                case.value("git", "rev-parse", f"refs/remotes/{name}/{branch}") == published,
                "sandbox tracking ref differs",
            )
            same_host(host, case.host_state())
            check_isolation(case)
            if repo.transport == "ssh":
                fixture.run("ssh-add", "-D")
            else:
                fixture.store.unlink()
            check_auth_refusal(case, name, repo)
            check_isolation(case)
            if repo.transport == "ssh":
                fixture.load_ssh_key()
            else:
                fixture.restore_https_credential()
            case.cli("stop")
            restored_tip = advance(fixture, repo, f"restored-{repo.transport}")
            case.cli("up", timeout=600)
            require(
                case.value("git", "rev-parse", "HEAD") == published,
                "authentication relaunch lost committed work",
            )
            case.git("fetch", name)
            require(
                case.value("git", "rev-parse", f"refs/remotes/{name}/main") == restored_tip,
                "restored credential did not fetch",
            )
            with reject_push(fixture, repo):
                rejected = case.refuse_sandbox(
                    ("git", "push", name, f"HEAD:refs/heads/rejected-{repo.transport}"),
                    "pre-receive hook declined",
                )
                output = rejected.stdout + rejected.stderr
                require(
                    "[remote rejected]" in output and f"rejected-{repo.transport}" in output,
                    "server rejection lacks a per-ref result",
                )
                require(
                    "fixture rejected this push" not in output and repo.url not in output,
                    "server rejection exposed private detail",
                )
            check_isolation(case)
            same_host(host, case.host_state())

        fixture.case(f"{repo.transport} fetch, pull, push, authentication and isolation", transport)
    case.cli("stop")
    case.cli("--clean")


def check_launch_scope(case):
    # An already open session and host review must enforce launch permissions
    # independently of any later frontend consent or attachment checks.
    case.host("config", "remote.origin.proxy", "https://changed.invalid")
    try:
        for action in (("fetch", "origin"), ("push", "origin", "HEAD:refs/heads/not-authorized")):
            result = case.fixture.podman(
                "exec",
                "-w",
                "/home/jailbox/project",
                case.container,
                "git",
                *action,
                check=False,
                audit=True,
                timeout=45,
            )
            refused(result, "Git permissions changed")
        refused(
            case.cli("review-prepare", "conditional-work", check=False), "Git permissions changed"
        )
        case.fixture.check_product_logs()
    finally:
        case.host("config", "--unset", "remote.origin.proxy")


def exercise_project_config(fixture):
    case = seed_case(fixture, "conditional", "https")
    # This case has no SSH remote. Only the directory-conditional helper can
    # supply credentials; the CA remains a global connection setting.
    conditional = fixture.root / "conditional.gitconfig"
    store = fixture.root / "conditional-credentials"
    helper = shlex.join(["store", "--file", str(store)])
    include = f"includeIf.gitdir:{case.project}/.path"
    write_file(store, fixture.credential)
    write_file(conditional, "")
    fixture.git("config", "--file", conditional, "credential.helper", helper)
    fixture.git("config", "--global", "--unset-all", "credential.helper")
    fixture.store.unlink()
    fixture.git_config(include, conditional)
    try:
        case.host("ls-remote", "origin", "refs/heads/main", timeout=15)
        case.cli("up", timeout=600)
        check_auth_refusal(case, "origin", case.remote)
        case.cli("stop")
        hooks = case.project / ".git/hooks"
        hooks.mkdir(mode=0o700, exist_ok=True)
        hooks.chmod(0o700)
        host_marker = fixture.root / "host-hook-marker"
        write_file(
            hooks / "pre-push", f"#!/bin/sh\nprintf ran > {shlex.quote(str(host_marker))}\n", 0o700
        )
        case.env = fixture.project_config(GIT_RELAY_PROJECT_CONFIG="true")
        case.cli("up", timeout=600)
        case.configure_author()
        case.git("fetch", "origin")
        case.shell(
            "umask 077; mkdir -p .git/hooks && printf '#!/bin/sh\\nprintf ran > sandbox-hook-marker\\n' > .git/hooks/pre-push && chmod 700 .git/hooks/pre-push"
        )
        host = case.host_state()
        case.git("switch", "-c", "conditional-work")
        case.git("commit", "--allow-empty", "-qm", "conditional")
        published = case.value("git", "rev-parse", "HEAD")
        refs = case.server_refs()
        case.git("push", "origin", "conditional-work")
        require(
            case.value("cat", "sandbox-hook-marker") == "ran", "sandbox pre-push hook did not run"
        )
        require(not host_marker.exists(), "host-only hook ran during relay push")
        assert_ref_update(case, refs, case.remote, "refs/heads/conditional-work", published)
        same_host(host, case.host_state())
        check_isolation(case)
        check_launch_scope(case)
        case.cli("stop")
        write_file(
            case.project / "jailbox.conf",
            f"DEV_IMAGE={DEV_IMAGE}\nGIT_RELAY=direct\nGIT_RELAY_PROJECT_CONFIG=true\nEPHEMERAL_HOME=true\n",
            0o600,
        )
        fixture.run(
            fixture.root / "bin/jailbox",
            "--no-editor",
            cwd=case.project,
            input_text="yes\nyes\n",
            audit=True,
            timeout=600,
        )
        check_launch_scope(case)
        case.cli("--clean")
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            fixture.git("config", "--global", "--unset-all", include)
            fixture.restore_https_credential()
            fixture.git_config(
                "credential.helper", shlex.join(["store", "--file", str(fixture.store)])
            )
            store.unlink(missing_ok=True)
        except Exception as error:
            if not failed:
                raise
            fixture.log(f"Could not restore fixture credential configuration: {error}")


def exercise_push_rules(fixture):
    case = seed_case(fixture, "push-rules")
    case.cli("up", timeout=600)
    case.configure_author()
    host = case.host_state()
    base = case.value("git", "rev-parse", "HEAD")
    case.git("switch", "-c", "feature")
    case.shell("printf feature > feature && git add feature && git commit -qm feature")
    case.git("push", "-u", "origin", "feature")
    old = case.value("git", "rev-parse", "HEAD")
    advanced = advance(fixture, case.remote, "rebase-main")
    case.git("fetch", "origin")
    case.git("rebase", "origin/main")
    rewritten = case.value("git", "rev-parse", "HEAD")
    require(
        rewritten != old and case.value("git", "rev-parse", "HEAD^") == advanced,
        "feature was not rebased",
    )
    refs = case.server_refs()
    case.git("push", "--force-with-lease", "origin", "feature")
    assert_ref_update(case, refs, case.remote, "refs/heads/feature", rewritten)
    elsewhere = advance(fixture, case.remote, "stale-feature", "feature")
    case.git("commit", "--amend", "-qm", "stale candidate")
    case.refuse_sandbox(("git", "push", "--force-with-lease", "origin", "feature"), "stale info")
    require(
        tip(fixture, case.remote, "refs/heads/feature") == elsewhere,
        "stale lease changed server ref",
    )
    case.git("tag", "fixture-tag")
    tag = case.value("git", "rev-parse", "refs/tags/fixture-tag")
    case.refuse_sandbox(("git", "push", "origin", "fixture-tag"), "GIT_RELAY_ALLOW=tags")
    case.refuse_sandbox(("git", "push", "origin", ":feature"), "GIT_RELAY_ALLOW=delete")
    case.git("switch", "main")
    require(case.value("git", "rev-parse", "HEAD") == base, "sandbox main unexpectedly advanced")
    refs = case.server_refs()
    case.git("push", "--force", "origin", "main")
    assert_ref_update(case, refs, case.remote, "refs/heads/main", base)
    same_host(host, case.host_state())

    for option in ("tags", "delete"):
        case.cli("stop")
        case.env = fixture.project_config(GIT_RELAY_ALLOW_0=option)
        case.cli("up", timeout=600)
        refs = case.server_refs()
        if option == "tags":
            case.git("push", "origin", "fixture-tag")
            assert_ref_update(case, refs, case.remote, "refs/tags/fixture-tag", tag)
            case.refuse_sandbox(("git", "push", "origin", ":feature"), "GIT_RELAY_ALLOW=delete")
        else:
            case.git("push", "origin", ":feature")
            assert_ref_update(case, refs, case.remote, "refs/heads/feature", None)
        same_host(host, case.host_state())
    case.cli("stop")
    case.cli("--clean")


def exercise_remotes(fixture):
    case = seed_case(fixture, "remote-refresh")
    replacement = fixture.new_server_repository("remote-replacement", "https")
    case.repositories.append(replacement)
    case.host("push", replacement.url, "main")
    new_tip = advance(fixture, replacement, "replacement-main")
    case.host("remote", "add", "removed", case.remote.url)
    case.cli("up", timeout=600)
    case.configure_author()
    case.git("remote", "add", "personal", "/tmp/personal.git")
    case.git("remote", "add", "added", "/tmp/conflicting.git")
    case.git("switch", "-c", "remote-work")
    case.shell("printf work > remote-work && git add remote-work && git commit -qm work")
    work = case.value("git", "rev-parse", "HEAD")
    case.shell("printf retained > uncommitted-remote")
    identity = case.container_state()
    before = case.sandbox_state()

    case.host("remote", "remove", "removed")
    case.host("remote", "set-url", "origin", replacement.url)
    case.host("remote", "add", "added", replacement.url)
    # Changed direct destinations must not silently replace the launch scope.
    case.refuse_launch("up", "Git permissions changed")
    fixture.podman("stop", case.container)
    case.refuse_launch("up", "Git permissions changed")
    case.host("remote", "remove", "added")
    case.host("remote", "set-url", "origin", case.remote.url)
    case.host("remote", "add", "removed", case.remote.url)
    host = case.host_state()
    case.cli("up", timeout=600)
    require(
        case.container_state() == identity and case.sandbox_state() == before,
        "resume changed identity or clone definitions",
    )
    case.git("fetch", "removed")
    refs = case.server_refs()
    case.git("push", "origin", "HEAD:refs/heads/resumed-old")
    assert_ref_update(case, refs, case.remote, "refs/heads/resumed-old", work)
    same_host(host, case.host_state())

    case.cli("stop")
    case.host("remote", "remove", "removed")
    case.host("remote", "set-url", "origin", replacement.url)
    case.host("remote", "add", "added", replacement.url)
    host = case.host_state()
    case.cli("up", timeout=600)
    require(
        case.value("git", "rev-parse", "HEAD") == work
        and case.value("cat", "uncommitted-remote") == "retained",
        "new launch lost clone work",
    )
    names = case.git("remote").stdout.splitlines()
    require(
        "removed" not in names and {"origin", "added", "personal"}.issubset(names),
        "remote membership did not refresh",
    )
    require(
        case.value("git", "remote", "get-url", "personal") == "/tmp/personal.git",
        "unrelated sandbox remote was lost",
    )
    require(
        case.value("git", "remote", "get-url", "added")
        == "ext::/usr/local/lib/jailbox/jailbox-container dev git added %S",
        "conflicting sandbox remote was not replaced",
    )
    require(
        case.value("git", "config", "--local", "--get", "branch.main.remote") == "origin"
        and case.value("git", "config", "--local", "--get", "branch.main.merge")
        == "refs/heads/main",
        "branch tracking changed",
    )
    for name in ("origin", "added"):
        refs = case.server_refs()
        case.git("fetch", name)
        require(
            case.value("git", "rev-parse", f"refs/remotes/{name}/main") == new_tip,
            "refreshed remote did not fetch from replacement",
        )
        require(case.server_refs() == refs, "remote fetch changed server refs")
        case.git("push", name, f"HEAD:refs/heads/refreshed-{name}")
        assert_ref_update(case, refs, replacement, f"refs/heads/refreshed-{name}", work)
    same_host(host, case.host_state())
    case.review_fetch()
    require(case.review_tip("remote-work") == work, "review of retained commit failed")
    case.cli("stop")
    # Keep this stopped registration for the uninstall confirmations.
    return case


def exercise_review(fixture):
    case = seed_case(fixture, "review")
    case.env = fixture.project_config(GIT_RELAY="hold", REVIEW_REQUIRED_PATHS_0="reviewed")
    case.cli("up", timeout=600)
    case.configure_author()
    case.git("switch", "-c", "held-review")
    case.shell("printf reviewed > reviewed && git add reviewed && git commit -qm review")
    held = case.value("git", "rev-parse", "HEAD")
    diagnostic = case.review_fetch()
    require('not serving branch "held-review"' in diagnostic, diagnostic)
    case.absent_review("held-review")
    first = json.loads(case.cli("review-prepare").stdout)
    require(first["candidate"] == held, "could not prepare the current sandbox branch")
    case.cli("review-apply", "held-review", held, first["token"])
    case.git("branch", "prunable")
    case.review_fetch()
    require(
        case.review_tip("held-review") == held and case.review_tip("prunable") == held,
        "live review fetch missed branches",
    )
    case.git("branch", "-D", "prunable")
    case.review_fetch("--prune")
    case.absent_review("prunable")

    host, server, clone = case.host_state(), case.server_refs(), case.sandbox_state()
    refused(
        case.host("push", "jailbox", "HEAD:refs/heads/not-published", check=False, audit=True),
        "the jailbox review remote is read-only",
    )
    unchanged(case, host, server)
    require(case.sandbox_state() == clone, "host review push changed sandbox state")
    case.host("pull", "--ff-only", "jailbox", "held-review", audit=True)
    require(
        case.host("rev-parse", "HEAD").stdout.strip() == held
        and (case.project / "reviewed").read_text() == "reviewed",
        "host did not pull the held branch",
    )
    require(
        not case.host("status", "--porcelain=v1").stdout, "host review pull left a dirty checkout"
    )
    require(case.server_refs() == server, "host review pull changed upstream refs")
    require(case.sandbox_state() == clone, "host review pull changed sandbox state")
    ordinary_refs = [
        line for line in case.host_state()["refs"] if line.startswith("refs/remotes/origin/")
    ]
    require(
        ordinary_refs == [line for line in host["refs"] if line.startswith("refs/remotes/origin/")],
        "review pull changed upstream tracking refs",
    )
    # Review the new commit over real SSH, then approve after stop. The
    # incoming snapshot retains the branch while fetch refuses to serve it.
    case.shell("printf approved > reviewed && git commit -qam 'host approval'")
    candidate = case.value("git", "rev-parse", "HEAD")
    handoff_host, handoff_clone = case.host_state(), case.sandbox_state()
    review = json.loads(case.cli("review-prepare", "held-review").stdout)
    require(
        review["candidate"] == candidate
        and base64.b64decode(review["branch"]) == b"held-review"
        and base64.b64decode(review["remote"]) == b"jailbox",
        "preparation did not identify the candidate, sandbox branch and review remote",
    )
    terminal = case.cli("review", "held-review", input_text="reject\n").stdout
    require("+approved" in terminal and "Review rejected." in terminal, terminal)
    same_host(handoff_host, case.host_state())
    require(case.sandbox_state() == handoff_clone, "host review changed the sandbox checkout")
    case.review_fetch("--prune")
    case.absent_review("held-review")
    case.cli("stop")
    stopped = case.host("ls-remote", "jailbox", "refs/heads/held-review", audit=True)
    require(
        not stopped.stdout and 'not serving branch "held-review"' in stopped.stderr,
        "stopped fetch served an unapproved branch",
    )
    result = case.cli("review-apply", "held-review", candidate, review["token"])
    require(json.loads(result.stdout)["result"] == "applied", result.stdout)
    require(
        case.host("rev-parse", "HEAD").stdout.strip() == held,
        "approval after stop changed the host branch",
    )
    case.host("fetch", "jailbox", audit=True)
    require(case.review_tip("held-review") == candidate, "stopped fetch missed the approved branch")
    require(case.server_refs() == server, "host review approval pushed to an upstream")

    # Reset a persistent home with an approved, unpublished commit and a dirty clone.
    case.env["JAILBOX_CONFIG_EPHEMERAL_HOME"] = "false"
    case.cli("up", timeout=600)
    case.shell("printf unsaved > README")
    registration = case.host("remote", "get-url", "jailbox").stdout
    case.cli("reset")
    require(case.cli("status").stdout == "absent\n", "reset left sandbox resources")
    require(case.host("remote", "get-url", "jailbox").stdout == registration, "lost review remote")
    require(
        case.host("ls-remote", "jailbox", "refs/heads/held-review", audit=True).stdout.split()
        == [candidate, "refs/heads/held-review"],
        "reset lost the approved branch or its review approval",
    )
    case.cli("up", timeout=600)
    require(case.value("git", "rev-parse", "HEAD") == candidate, "reset lost unpublished work")
    require(case.value("cat", "README") == "unsaved", "reset lost uncommitted edits")
    case.cli("stop")
    main_review_refs = case.host(
        "for-each-ref", f"--format={REF_FORMAT}", "refs/remotes/jailbox/"
    ).stdout
    linked = fixture.allocate_project("linked")
    case.host("worktree", "add", "-b", "linked-branch", linked, "HEAD")
    worktree = RelayCase(fixture, linked, case.remote)
    worktree.env = fixture.project_config(GIT_RELAY="hold", REVIEW_REQUIRED_PATHS_0="reviewed")
    write_file(linked / "linked-marker", "linked branch\n", 0o644)
    worktree.host("add", "linked-marker")
    worktree.host("commit", "-qm", "linked branch")
    linked_tip = worktree.host("rev-parse", "HEAD").stdout.strip()
    worktree.container = fixture.register_project(linked)
    helper = fixture.root / "bin/git-remote-jailbox"
    saved = helper.with_name("git-remote-jailbox.saved")
    helper.rename(saved)
    try:
        result = worktree.cli("up", timeout=600)
        require(
            "git-remote-jailbox is not on PATH" in result.stdout + result.stderr,
            "missing review-helper warning",
        )
    finally:
        failed = sys.exc_info()[0] is not None
        try:
            saved.rename(helper)
        except OSError as error:
            if not failed:
                raise
            fixture.log(f"Could not restore review helper: {error}")
    review_name = (
        "jailbox-" + Path(worktree.host("rev-parse", "--absolute-git-dir").stdout.strip()).name
    )
    require(
        review_name == "jailbox-" + linked.name,
        "linked worktree name differs from fixture identity",
    )
    require(
        worktree.value("git", "symbolic-ref", "HEAD") == "refs/heads/linked-branch"
        and worktree.value("git", "rev-parse", "HEAD") == linked_tip
        and linked_tip != held,
        "linked clone used the main checkout branch",
    )
    require(
        worktree.value("cat", "linked-marker") == "linked branch",
        "linked clone lacks branch contents",
    )
    require(
        worktree.host("remote", "get-url", review_name).stdout.startswith("jailbox::"),
        "linked review was not registered",
    )
    worktree.host("fetch", review_name, audit=True)
    require(
        worktree.host("rev-parse", f"refs/remotes/{review_name}/linked-branch").stdout.strip()
        == linked_tip,
        "linked review fetch missed its branch",
    )
    require(
        case.host("remote", "get-url", "jailbox").stdout == registration
        and case.host("for-each-ref", f"--format={REF_FORMAT}", "refs/remotes/jailbox/").stdout
        == main_review_refs,
        "linked fetch changed main registration",
    )
    worktree.configure_author()
    worktree.shell("printf linked-approval > reviewed && git commit -qam 'linked approval'")
    linked_candidate = worktree.value("git", "rev-parse", "HEAD")
    prepared = json.loads(worktree.cli("review-prepare").stdout)
    require(
        base64.b64decode(prepared["remote"]).decode() == review_name,
        "preparation did not identify the linked worktree's review remote",
    )
    linked_review = worktree.cli("review", input_text="approve\ny\n")
    require(
        "[y/N]" in linked_review.stdout
        and worktree.host("rev-parse", "HEAD").stdout.strip() == linked_candidate
        and (linked / "reviewed").read_text() == "linked-approval",
        "linked integration did not merge the approved candidate",
    )
    project_hash = worktree.container.rsplit("-", 1)[1]
    approvals = fixture.root / "state/jailbox/projects" / project_hash / "git-relay/approvals"
    require(approvals.is_dir() and any(approvals.iterdir()), "linked approval record is missing")
    worktree.cli("stop")
    worktree.cli("--clean")
    require(not approvals.exists(), "linked cleanup kept review approvals")
    require(
        review_name not in worktree.host("remote").stdout.splitlines()
        and not worktree.host("for-each-ref", f"refs/remotes/{review_name}/").stdout,
        "linked cleanup left its registration",
    )
    require(
        case.host("remote", "get-url", "jailbox").stdout == registration
        and case.host("for-each-ref", f"--format={REF_FORMAT}", "refs/remotes/jailbox/").stdout
        == main_review_refs,
        "linked cleanup changed main registration",
    )
    require(case.server_refs() == server, "linked worktree operations changed upstream refs")
    return case


def exercise_collision(fixture):
    case = seed_case(fixture, "review-collision")
    case.host("remote", "add", "jailbox", case.remote.url)
    case.host("fetch", "jailbox")
    host, server = case.host_state(), case.server_refs()
    result = case.cli("up", timeout=600)
    require(
        'already has a remote named "jailbox"; jailbox did not register its review remote'
        in result.stdout + result.stderr,
        "launch did not report user remote collision",
    )
    unchanged(case, host, server)
    case.cli("stop")
    case.cli("--clean")
    unchanged(case, host, server)


def uninstall(fixture, cases, answer, *, unsafe=False):
    """Uninstall publicly; exactly the given cases' review remotes must be listed."""
    result = fixture.run(
        "bash",
        ROOT / "install.sh",
        "--uninstall",
        cwd=ROOT,
        input_text=answer + "\n",
        audit=True,
    )
    output = result.stdout + result.stderr
    # Uninstall continues past registrations it cannot inspect or remove. An empty
    # list proves nothing then.
    problems = [line for line in output.splitlines() if line.startswith(("Notice:", "Warning:"))]
    if unsafe:
        require(
            len(problems) == 1
            and "left review remote" in problems[0]
            and str(cases[0].project) in problems[0],
            "missing unsafe registration warning",
        )
        problems.clear()
    require(not problems, f"uninstall could not handle every registration: {problems}")
    expected = {f'  "jailbox" in "{case.project}"' for case in cases}
    listed = {line for line in output.splitlines() if line.startswith('  "jailbox')}
    require(
        ("Remove them? [y/N]" in output) == bool(cases) and listed == expected,
        "uninstall did not list exactly the expected review remotes",
    )
    require(
        not (fixture.root / "bin/jailbox").exists()
        and not (fixture.root / "install/jailbox").exists(),
        "uninstall left installation",
    )
    return output


@contextmanager
def restored_installation(fixture):
    """Public --clean still owns the fixture's remaining stopped resources."""
    try:
        yield
    finally:
        failed = sys.exc_info()[0] is not None
        if not (fixture.root / "bin/jailbox").exists():
            try:
                fixture.install()
            except Exception as error:
                if not failed:
                    raise
                fixture.log(f"Could not restore the disposable installation for cleanup: {error}")


def exercise_empty_uninstall(fixture):
    """Every earlier case must have removed its own review registration."""
    with restored_installation(fixture):
        uninstall(fixture, (), "n")


def exercise_uninstall(fixture, cases):
    before = [case.host_state() for case in cases]
    ordinary = [case.host_state(ignore_review=True) for case in cases]
    servers = [case.server_refs() for case in cases]
    for case in cases:
        require(
            case.host("remote", "get-url", "jailbox").stdout.startswith("jailbox::")
            and bool(case.host("for-each-ref", "refs/remotes/jailbox/").stdout),
            "uninstall fixture lacks review registration or tracking refs",
        )

    with restored_installation(fixture):
        require(
            "Left the remotes in place" in uninstall(fixture, cases, "n"),
            "uninstall did not acknowledge declined removal",
        )
        for case, snapshot, refs in zip(cases, before, servers):
            unchanged(case, snapshot, refs)
        fixture.install()
        uninstall(fixture, cases, "y")
        for case, snapshot, refs in zip(cases, ordinary, servers):
            require(
                "jailbox" not in case.host("remote").stdout.splitlines()
                and not case.host("for-each-ref", "refs/remotes/jailbox/").stdout,
                "confirmed uninstall left review remote or refs",
            )
            same_host(snapshot, case.host_state(ignore_review=True))
            require(case.server_refs() == refs, "uninstall changed upstream refs")


def exercise_review_cleanup(fixture):
    """A failed uninstall must preserve the receipt for safe cleanup."""
    for action in ("clean", "uninstall"):
        case = seed_case(fixture, f"cleanup-{action}")
        case.cli("up")
        case.host("fetch", "jailbox")
        require(case.host("for-each-ref", "refs/remotes/jailbox/").stdout, "missing review refs")
        marker = fixture.root / f"ran-{action}"
        hook = case.project / ".git/hooks/reference-transaction"
        case.host("config", "core.hooksPath", ".git/hooks")
        hook.parent.mkdir(exist_ok=True)
        write_file(hook, f"#!/bin/sh\ntouch {shlex.quote(str(marker))}\n", 0o755)
        config = case.project / ".git/config"
        before = config.read_bytes()
        require(b'[remote "jailbox"]' in before, "missing review registration")
        # Catch even read-only Git invocations independently of the hook.
        probe = fixture.root / "bin/git"
        require(not probe.exists(), "fixture Git path already occupied")
        git = shutil.which("git", path=fixture.original["PATH"])
        write_file(
            probe,
            f"""#!/bin/sh
podman container exists {shlex.quote(case.container)}
if [ "$?" != 1 ]; then touch {shlex.quote(str(marker))}; exit 91; fi
exec {shlex.quote(git)} "$@"
""",
            0o755,
        )
        try:
            if action == "uninstall":
                with restored_installation(fixture):
                    writer = case.container + "-writer"
                    fixture.reserve("container", writer, fixture.resources)
                    fixture.podman(
                        "run",
                        "--detach",
                        "--name",
                        writer,
                        "--network=none",
                        "--volume",
                        f"{case.project}:/checkout:rw,Z",
                        "--pull=never",
                        DEV_IMAGE,
                        "sleep",
                        "infinity",
                    )
                    try:
                        output = uninstall(fixture, (case,), "y", unsafe=True)
                        require(
                            "a container can write to the host repository" in output,
                            "uninstall missed the writable checkout mount",
                        )
                    finally:
                        fixture.podman("rm", "-f", "--time", "0", writer)
                    running = fixture.run(
                        "podman",
                        "container",
                        "inspect",
                        "--format",
                        "{{.State.Running}}",
                        case.container,
                    )
                    require(running.stdout.strip() == "true", "uninstall stopped the sandbox")
                    receipt = (
                        fixture.root
                        / "state/jailbox/projects"
                        / case.container.rsplit("-", 1)[1]
                        / "git-relay/review-registration"
                    )
                    require(receipt.exists(), "unsafe uninstall forgot the review registration")
                require(
                    config.read_bytes() == before and not marker.exists(),
                    "failed uninstall changed the checkout",
                )
                probe.unlink()
            case.cli("--clean")
        finally:
            probe.unlink(missing_ok=True)
        require(not marker.exists(), "clean used Git too early or executed a checkout hook")
        require(
            b'[remote "jailbox"]' not in config.read_bytes()
            and not case.host("for-each-ref", "refs/remotes/jailbox/").stdout,
            "clean left an owned remote or tracking refs",
        )
