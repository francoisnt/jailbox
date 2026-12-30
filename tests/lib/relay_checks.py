"""Exercise the check remote and configured commit hook in both relay modes."""

import fcntl
import json

from lifecycle_reconnection import Reconnection, wait_for
from relay_additional import seed_case
from relay_fixture import write_file
from relay_retained import refused, require, same_host


def launch_session(case, *warnings):
    result = case.cli("up", timeout=600)
    require("Sandbox is ready" in result.stdout, result.stdout)
    for warning in warnings:
        require(result.stderr.count(warning) == 1, result.stderr)
    if not warnings:
        for message in (
            "sandbox Git remote",
            "sandbox Git uses",
            "could not verify the sandbox Git",
            "advisory Git hooks",
        ):
            require(message not in result.stderr, result.stderr)
    require("private-destination" not in result.stderr + result.stdout, "Git setting leaked")
    return result


def check_hook_collision(case):
    key = "hook.jailbox-path-permissions.command"
    require(
        case.value("git", "config", "--get-all", key) == "personal-hook", "lost personal command"
    )
    require(
        case.git("config", "--local", "--get", key, check=False).returncode == 1,
        "shadowed personal command",
    )
    require(
        case.value("git", "config", "--local", "hook.jailbox-commit-check.command").endswith(
            " check-commit"
        ),
        "lost independent hook",
    )


def exercise_session(case, mode):
    # A login profile can change the destination after the noninteractive check.
    # Install this before recreating the container with its retained home.
    case.shell("""set -e
umask 077
printf retained > "$HOME/private-marker"
printf unpublished > unfinished
cat > "$HOME/.bash_profile" <<'PROFILE'
echo login >> "$HOME/logins"
export GIT_CONFIG_GLOBAL=$HOME/login-git
PROFILE
git config --file "$HOME/login-git" remote.jailbox-check.pushurl private-destination
""")
    tip = case.value("git", "rev-parse", "HEAD")
    case.cli("stop")
    launch_session(case)
    case.shell("""set -e
printf 'export GIT_CONFIG_GLOBAL=$HOME/developer-git\\n' > "$HOME/.bashrc"
git config --file "$HOME/developer-git" hook.jailbox-path-permissions.command personal-hook
git config --file "$HOME/developer-git" remote.origin.url private-destination
""")
    case.git(
        "config",
        "--global",
        "remote.origin.pushurl",
        case.value("git", "config", "--local", "remote.origin.url"),
    )
    hook = "advisory Git hooks were skipped for hook.jailbox-path-permissions"
    launch_session(case, 'sandbox Git remote "origin"', hook)
    check_hook_collision(case)
    case.git("config", "--global", "--unset", "remote.origin.url")
    case.git("config", "--global", "--unset", "remote.origin.pushurl")
    case.git("config", "--global", "remote.jailbox-check.pushurl", "private-destination")
    case.fixture.podman("stop", case.container)
    launch_session(case, 'sandbox Git remote "jailbox-check"', hook)
    check_hook_collision(case)
    case.git("config", "--global", "--unset", "remote.jailbox-check.pushurl")
    case.shell('test ! -e "$HOME/logins"')
    require(
        case.value("/bin/bash", "-ilc", "git remote get-url --push jailbox-check")
        == "private-destination",
        "login rewrite missing",
    )
    case.shell('echo "exit 39" >> "$HOME/.bash_profile"')
    broken = case.sandbox("/bin/bash", "-ilc", "true", check=False)
    require(broken.returncode == 39, "login did not fail")
    case.shell('mv "$HOME/.bash_profile" "$HOME/.bash_profile.disabled"')
    case.sandbox("/bin/bash", "-ilc", "true")
    require(case.value("git", "rev-parse", "HEAD") == tip, "profile recovery lost a commit")
    case.shell(
        'test "$(cat "$HOME/private-marker")" = retained && test "$(cat unfinished)" = unpublished'
    )

    case.shell("""git init -q "$HOME/other"
echo 'export GIT_DIR=$HOME/other/.git' >> "$HOME/.bashrc"
""")
    launch_session(case, "another checkout or repository")
    case.sandbox(
        "sh",
        "-ec",
        """mkdir -p "$HOME/bin"
printf '#!/bin/sh\\n%s\\n' "$1" > "$HOME/bin/git"
chmod 700 "$HOME/bin/git"
echo 'export PATH=$HOME/bin:$PATH' > "$HOME/.bashrc"
""",
        "fixture",
        "exec sleep 60" if mode == "hold" else "echo private-destination >&2; exit 9",
    )
    launch_session(case, "could not verify the sandbox Git")
    case.shell('rm "$HOME/.bashrc"')
    launch_session(case)


def exercise_setup_conflict(fixture):
    case = seed_case(fixture, "check-home-setup")
    write_file(
        case.project / "setup.sh",
        """#!/bin/sh
set -eu
git config --global hook.jailbox-path-permissions.command personal-hook
git config --global remote.jailbox-check.pushurl private-destination
""",
        0o755,
    )
    case.env = fixture.project_config(
        DEV_IMAGE="jailbox-test-fedora", GIT_RELAY="hold", HOME_SETUP_SCRIPT="setup.sh"
    )
    launch_session(
        case,
        'sandbox Git remote "jailbox-check"',
        "advisory Git hooks were skipped for hook.jailbox-path-permissions",
    )
    check_hook_collision(case)
    case.cli("--clean")


def exercise_image_settings(fixture):
    case = seed_case(fixture, "image-settings")
    case.env = fixture.project_config(
        DEV_IMAGE="jailbox-test-fedora",
        GIT_RELAY="hold",
        EPHEMERAL_HOME="false",
        HOME_SETUP_SCRIPT="setup.sh",
    )

    def container_and_image():
        result = fixture.podman(
            "container", "inspect", case.container, "--format", "{{.Id}} {{.Image}}"
        )
        return result.stdout.split()

    # Without the image selector Git would also read the XDG file, so
    # check_hook_collision would see two commands instead of one.
    write_file(
        case.project / "setup.sh",
        """#!/bin/sh
set -eu
test "$GIT_CONFIG_GLOBAL" = "$HOME/.gitconfig"
git config --global remote.origin.pushurl private-destination
git config --global hook.jailbox-path-permissions.command personal-hook
mkdir -p "$HOME/.config/git"
git config --file "$HOME/.config/git/config" hook.jailbox-path-permissions.command unexpected-hook
""",
        0o755,
    )
    launch_session(
        case,
        'sandbox Git remote "origin"',
        "advisory Git hooks were skipped for hook.jailbox-path-permissions",
    )
    require(case.git_series("Fedora") >= (2, 54), "need Git 2.54 for configured hooks")
    check_hook_collision(case)
    require(
        case.value("git", "rev-parse", "--show-toplevel") == "/home/jailbox/project",
        "image redirected checkout",
    )
    case.configure_author()
    case.git("commit", "--allow-empty", "-qm", "unpublished")
    refs = case.server_refs()
    host = case.host_state()
    result = case.git("push", "jailbox-check", "HEAD")
    require(
        "Nothing was published" in result.stderr and refs == case.server_refs(),
        "unexpected publication",
    )
    same_host(host, case.host_state())
    container, image = container_and_image()
    case.shell('echo "[private-destination" > "$GIT_CONFIG_GLOBAL"')
    case.cli("stop")
    launch_session(case, "could not verify the sandbox Git")
    next_container, next_image = container_and_image()
    require(next_container != container, "malformed settings need a fresh container")
    require(next_image == image, "changing home settings rebuilt the wrapper image")
    case.cli("--clean")


def interrupt_commit(tunnel, relay, commit):
    # Hold a mirror view until the check owns the review lock. This puts
    # the disconnect after admission and before Git can accept the commit.
    view = next(relay.glob("mirror-*.view.lock"))
    with view.open("rb") as mirror, (relay / "review.lock").open("rb") as review:
        fcntl.flock(mirror, fcntl.LOCK_EX)

        def checking():
            try:
                fcntl.flock(review, fcntl.LOCK_SH | fcntl.LOCK_NB)
            except BlockingIOError:
                return True
            fcntl.flock(review, fcntl.LOCK_UN)
            return False

        with tunnel.request("git", *commit) as request:
            wait_for(checking, "commit check did not start")
            dropped = tunnel.drop()
            require(request.wait(timeout=10) != 0, "interrupted commit check succeeded")
    output = tunnel.interrupted_output
    require(
        output.count("jailbox stop") == 1
        and "--no-verify" in output
        and "outcome is unknown" in output,
        output,
    )
    return dropped


def exercise_checks(fixture):
    exercise_image_settings(fixture)
    exercise_setup_conflict(fixture)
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
            EPHEMERAL_HOME="false",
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
        launch_session(case)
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
        require(
            "git push jailbox-check HEAD" in rules
            and "committed history only" in rules
            and "relay's check endpoint publishes nothing" in rules
            and "redirected elsewhere can publish" in rules,
            rules,
        )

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
        dropped = (
            interrupt_commit(tunnel, state / "git-relay", commit)
            if mode == "hold"
            else tunnel.drop()
        )
        try:
            # Direct Podman execution bypasses SSH's filtering of Fedora's
            # repository overrides. Keep the global file for the commit author.
            failure = fixture.podman(
                "exec",
                "-w",
                "/home/jailbox/project",
                case.container,
                "env",
                "-u",
                "GIT_DIR",
                "-u",
                "GIT_WORK_TREE",
                "-u",
                "GIT_COMMON_DIR",
                "-u",
                "GIT_INDEX_FILE",
                "-u",
                "GIT_OBJECT_DIRECTORY",
                "-u",
                "GIT_CONFIG",
                "git",
                *commit,
                check=False,
                audit=True,
            )
            refused(failure, "the jailbox commit check did not pass")
            require(
                failure.stderr.count("jailbox stop") == 1
                and "deletes ephemeral homes" in failure.stderr
                and "--config" in failure.stderr
                and "matching machine environment" in failure.stderr
                and "may be reconnecting" in failure.stderr
                and "--no-verify" in failure.stderr,
                failure.stderr,
            )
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
            "jailbox stop" not in unavailable.stderr
            and "reconnect" not in unavailable.stderr
            and "--no-verify" in unavailable.stderr
            and case.value("git", "rev-parse", "HEAD") == merged,
            "disabled transport should block the commit without connection advice",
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
        exercise_session(case, mode)
        case.git("remote", "remove", "jailbox-check")
        case.git("remote", "add", "jailbox-check", "/tmp/personal-check.git")
        config = state / "git-relay/clone/.git/config"
        personal = config.read_bytes()
        require(b"/tmp/personal-check.git" in personal, "missing personal remote")
        for phase in ("reuse", "resume"):
            if phase == "resume":
                fixture.podman("stop", case.container)
            launch_session(case, 'sandbox Git remote "jailbox-check"')
            require(config.read_bytes() == personal, f"{phase} changed personal configuration")

        case.cli("stop")
        tag = f"localhost/{case.container}-image:latest"
        fixture.podman("image", "tag", "jailbox-test-fedora", tag)
        previous = fixture.podman("image", "inspect", tag, "--format", "{{.Id}}").stdout
        result = case.refuse_launch("up", "a sandbox Git remote already uses jailbox-check")
        require(f"open '{config}' in a text editor" in result.stderr, result.stderr)
        require(
            'Rename or remove the [remote "jailbox-check"] section' in result.stderr
            and "section in that file." in result.stderr
            and "Repeat your original launch" in result.stderr,
            result.stderr,
        )
        require(
            fixture.podman("image", "inspect", tag, "--format", "{{.Id}}").stdout == previous,
            "sandbox remote collision changed the project wrapper image tag",
        )
        require(config.read_bytes() == personal, "fresh launch changed personal configuration")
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
