"""Exercise the check remote and configured commit hook in both relay modes."""

import json

from lifecycle_reconnection import Reconnection
from relay_additional import seed_case
from relay_fixture import write_file
from relay_retained import refused, require, same_host


def exercise_checks(fixture):
    for mode in ("hold", "direct"):
        case = seed_case(fixture, f"check-{mode}")
        for path in ("protected", "review", "ordinary"):
            write_file(case.project / path, "base\n", 0o644)
        exclude = case.project / case.host("rev-parse", "--git-path", "info/exclude").stdout.strip()
        exclude.parent.mkdir(mode=0o700, exist_ok=True)
        write_file(exclude, "/private\n")
        case.host("add", "protected", "review", "ordinary")
        case.host("commit", "-qm", "path policy baseline")
        case.host("push", "origin", "main")
        # Leave the protected change reachable only from the upstream.
        # Git can update its tracking ref even when given the raw address.
        case.host("switch", "-qc", "upstream-policy")
        write_file(case.project / "protected", "verified upstream change\n", 0o644)
        case.host("commit", "-qam", "upstream policy change")
        upstream_policy = case.host("rev-parse", "HEAD").stdout.strip()
        case.host("push", "origin", "HEAD:refs/heads/upstream-policy")
        case.host("switch", "-q", "main")
        case.host("branch", "-D", "upstream-policy")
        case.host("update-ref", "-d", "refs/remotes/origin/upstream-policy")
        require(
            not case.host("for-each-ref", "--contains", upstream_policy).stdout,
            "upstream-only commit is reachable from a host ref",
        )
        case.env = fixture.project_config(
            DEV_IMAGE="jailbox-test-fedora",
            GIT_RELAY=mode,
            READONLY_PATHS_0="protected",
            REVIEW_REQUIRED_PATHS_0="review",
            HIDDEN_PATHS_0="private",
        )
        case.host("remote", "add", "jailbox-check", case.remote.url)
        case.refuse_launch("up", "a host Git remote already uses jailbox-check")
        case.host("remote", "remove", "jailbox-check")
        case.host("config", "user.name", "Host Project")
        work = fixture.root / f"tunnel-{mode}"
        work.mkdir(mode=0o700)
        state = fixture.root / "state/jailbox/projects" / case.container.rsplit("-", 1)[1]
        tunnel = Reconnection(
            work, fixture.root / "bin/jailcore", case.project, case.container, state, env=case.env
        )
        case.env = tunnel.env
        case.cli("up", timeout=600)
        settings = case.git("config", "--list").stdout.splitlines()
        require(
            not any(setting.startswith(("user.name=", "user.email=")) for setting in settings),
            "relay imported a host identity",
        )
        case.shell('test ! -e "$HOME/.gitconfig"')
        require(case.git_series("Fedora") >= (2, 54), "Fedora fixture needs Git 2.54 or newer")
        case.git("config", "--global", "user.name", "Check Fixture")
        case.git("config", "--global", "user.email", "check-fixture@example.invalid")
        rules = case.value("cat", "/run/jailbox/path-policy.txt")
        require("git push jailbox-check HEAD" in rules and "committed history only" in rules, rules)

        fetch = case.git("fetch", "--all", "--verbose")
        require(
            "jailbox-check" not in fetch.stdout + fetch.stderr, "fetch --all used the check remote"
        )
        case.git("fetch", "jailbox-check")
        require(not case.git("ls-remote", "jailbox-check").stdout, "check remote listed a ref")

        host, server = case.host_state(), case.server_refs()
        check_url = case.value("git", "remote", "get-url", "jailbox-check")
        origin_url = case.value("git", "remote", "get-url", "origin")
        # Keep the check active. Retry the very same commit after automatic
        # reconnection, including when Git supports the configured pre-commit hook.
        commit = (
            "-c",
            f"url.{origin_url}.insteadOf={check_url}",
            "-c",
            "push.gpgSign=true",
            "-c",
            "push.pushOption=fixture-option",
            "commit",
            "--allow-empty",
            "-qm",
            "pinned check transport",
        )
        before = case.value("git", "rev-parse", "HEAD")
        dropped = tunnel.drop()
        try:
            failure = fixture.podman(
                "exec",
                "-w",
                "/home/jailbox/project",
                case.container,
                "git",
                *commit,
                check=False,
                audit=True,
            )
            refused(failure, "the jailbox commit check did not pass")
        finally:
            tunnel.recover(*dropped)
        require(before == case.value("git", "rev-parse", "HEAD"), "offline commit succeeded")
        case.git(*commit)
        case.git("push", "jailbox-check", "HEAD")
        case.check_author("Check Fixture", "check-fixture@example.invalid")
        require(case.server_refs() == server, "the hook sent a check commit to the real remote")

        case.git("switch", "-qc", "review-work")
        case.shell(
            "mkdir -p .git/hooks && "
            "printf '#!/bin/sh\n: > .git/project-pre-commit-ran\n' > .git/hooks/pre-commit && "
            "chmod 755 .git/hooks/pre-commit && printf 'review\n' > review"
        )
        case.git("commit", "-qam", "review-required change")
        case.sandbox("test", "-f", ".git/project-pre-commit-ran")
        review = case.value("git", "rev-parse", "HEAD")
        case.refuse_sandbox(("git", "push", "jailbox-check", "HEAD"), "needs host review")
        require(
            not case.git("for-each-ref", "refs/remotes/jailbox-check/").stdout,
            "check created a tracking ref",
        )
        require(
            review
            in case.value(
                "git", "fetch", "--negotiate-only", "--negotiation-tip=HEAD", "jailbox-check"
            ).splitlines(),
            "check did not acknowledge the previous upload",
        )
        upstream_message = (
            "GIT_RELAY=hold refuses" if mode == "hold" else 'review-required path "review"'
        )
        case.refuse_sandbox(("git", "push", "origin", "HEAD"), upstream_message)

        case.git("switch", "-qc", "blocked-work")
        case.shell("chmod u+w protected && printf 'blocked\n' > protected")
        tip = case.value("git", "rev-parse", "HEAD")
        rejected = case.git("commit", "-qam", "protected change", check=False)
        refused(rejected, 'read-only path "protected"')
        require(
            "--no-verify" in rejected.stderr and "/run/jailbox/path-policy.txt" in rejected.stderr,
            rejected.stderr,
        )
        require(
            "reconnect" not in rejected.stderr and "jailbox stop" not in rejected.stderr,
            "policy refusal gave relay-recovery advice",
        )
        require(case.value("git", "rev-parse", "HEAD") == tip, "refused commit changed HEAD")

        # A path commit uses its own index. An unrelated staged protected
        # change must be ignored for that commit and checked on the next one.
        case.git("add", "protected")
        case.shell("printf 'allowed\n' > ordinary")
        case.git("commit", "-qm", "path commit", "--", "ordinary")
        refused(
            case.git("commit", "-qm", "blocked index", check=False), 'read-only path "protected"'
        )
        case.git("commit", "-qm", "bypassed commit", "--no-verify")
        refused(case.git("commit", "--amend", "--no-edit", check=False), "--no-verify")
        case.git("commit", "--amend", "--no-edit", "--no-verify")
        case.refuse_sandbox(("git", "push", "jailbox-check", "HEAD"), 'read-only path "protected"')

        case.git("switch", "-qc", "hidden-work", "review-work")
        case.shell("printf 'hidden\n' > private")
        case.git("add", "-f", "private")
        refused(case.git("commit", "-qm", "hidden change", check=False), '"private"')
        case.git("commit", "-qm", "hidden change", "--no-verify")
        case.refuse_sandbox(("git", "push", "jailbox-check", "HEAD"), '"private"')

        case.git("switch", "-qc", "automatic-merge", "review-work")
        case.git("commit", "--allow-empty", "-qm", "distinct parent")
        case.git("merge", "--no-edit", "blocked-work")
        case.refuse_sandbox(("git", "push", "jailbox-check", "HEAD"), 'read-only path "protected"')

        # The protected version is legitimate from the upstream parent.
        # Its comparison still contains a review-required change.
        case.git("switch", "-qc", "third-parent", "main")
        case.shell("printf 'third parent\n' > extra && git add extra")
        case.git("commit", "-qm", "third parent")
        case.git("switch", "-qc", "merge-work", "review-work")
        case.git("merge", "--no-ff", "--no-commit", "origin/upstream-policy", "third-parent")
        case.git("commit", "-qm", "finish verified merge")
        parents = case.value("git", "show", "-s", "--format=%P", "HEAD").split()
        require(len(parents) == 3, "fixture did not create a three-parent merge")
        case.refuse_sandbox(("git", "push", "jailbox-check", "HEAD"), "needs host review")
        merged = case.value("git", "rev-parse", "HEAD")
        # Make the check transport unavailable to this invocation without
        # stopping the sandbox during the hook.
        unavailable = case.git(
            "-c",
            "protocol.ext.allow=never",
            "commit",
            "--allow-empty",
            "-qm",
            "offline",
            check=False,
        )
        refused(unavailable, "the jailbox commit check did not pass")
        require(
            "jailbox stop" in unavailable.stderr
            and "deletes ephemeral homes" in unavailable.stderr
            and "--config" in unavailable.stderr
            and "matching machine environment" in unavailable.stderr
            and "reconnects on its own" in unavailable.stderr
            and "--no-verify" in unavailable.stderr
            and case.value("git", "rev-parse", "HEAD") == merged,
            "unavailable check did not block the commit with recovery guidance",
        )
        case.git(
            "-c",
            "protocol.ext.allow=never",
            "commit",
            "--no-verify",
            "--allow-empty",
            "-qm",
            "offline",
        )
        case.git("reset", "--hard", merged)

        same_host(host, case.host_state())
        require(server == case.server_refs(), "checks changed upstream refs")
        report = case.review_fetch()
        require(
            "not serving branch" in report and "protected" in report and "private" in report, report
        )
        for name in ("review-work", "merge-work"):
            require(f'not serving branch "{name}"' in report, report)
            case.absent_review(name)
        case.absent_review("blocked-work")
        case.absent_review("hidden-work")

        prepared = json.loads(case.cli("review-prepare", "merge-work").stdout)
        require(prepared["candidate"] == merged, "review could not read the withheld branch")
        before_approval = case.host_state()
        approved = case.cli("review-apply", "merge-work", merged, prepared["token"])
        require(json.loads(approved.stdout)["result"] == "applied", approved.stdout)
        same_host(before_approval, case.host_state())
        case.review_fetch()
        require(case.review_tip("review-work") == review, "host fetch withheld approved history")
        require(case.review_tip("merge-work") == merged, "host fetch withheld the approved merge")
        case.absent_review("blocked-work")
        case.absent_review("hidden-work")
        output = case.git("push", "jailbox-check", "HEAD")
        require(
            "pushed commits only" in output.stderr and "Nothing was published" in output.stderr,
            output.stderr,
        )
        if mode == "hold":
            case.refuse_sandbox(("git", "push", "origin", "HEAD"), "GIT_RELAY=hold refuses")
        else:
            case.git("push", "origin", "HEAD:refs/heads/approved-work")
            require(
                case.server_tip("approved-work") == merged, "direct push withheld approved work"
            )
        if mode == "direct":
            case.git("remote", "remove", "jailbox-check")
            case.git("remote", "add", "jailbox-check", "/tmp/personal-check.git")
            case.cli("stop")
            tag = f"localhost/{case.container}-image:latest"
            fixture.podman("image", "tag", "jailbox-test-fedora", tag)
            previous = fixture.podman("image", "inspect", tag, "--format", "{{.Id}}").stdout
            result = case.refuse_launch("up", "a sandbox Git remote already uses jailbox-check")
            project_hash = case.container.rsplit("-", 1)[1]
            config = (
                fixture.root
                / "state/jailbox/projects"
                / project_hash
                / "git-relay/clone/.git/config"
            )
            require(f"open '{config}' in a text editor" in result.stderr, result.stderr)
            require(
                'Rename or remove the [remote "jailbox-check"] section' in result.stderr
                and "included Git config file that defines it" in result.stderr
                and "Repeat your original launch" in result.stderr,
                result.stderr,
            )
            require(
                fixture.podman("image", "inspect", tag, "--format", "{{.Id}}").stdout == previous,
                "sandbox remote collision changed the project wrapper image tag",
            )
        case.cli("--clean")

    off = seed_case(fixture, "check-off")
    off.env = fixture.project_config(DEV_IMAGE="jailbox-test-fedora", GIT_RELAY="off")
    off.cli("up", timeout=600)
    require(off.git_series("Fedora") >= (2, 54), "off fixture needs Git with configured hooks")
    require("jailbox-check" not in off.git("remote").stdout.splitlines(), "relay-off check remote")
    hook = off.git("config", "--get", "hook.jailbox-commit-check.command", check=False)
    require(hook.returncode == 1 and not hook.stdout, "relay-off commit hook")
    require(
        "jailbox-check" not in off.value("cat", "/run/jailbox/path-policy.txt"),
        "relay-off rules mention the check remote",
    )
    off.cli("--clean")
