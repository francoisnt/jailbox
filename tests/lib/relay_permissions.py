"""Exercise the configured permission hooks with the Fedora sandbox's Git."""

from relay_additional import seed_case
from relay_fixture import write_file
from relay_retained import require


def exercise_permissions_hooks(fixture):
    case = seed_case(fixture, "permission-hooks")
    protected = "protected.txt"
    write_file(case.project / protected, "base\n", 0o644)
    case.host("add", "--", protected)
    case.host("commit", "-qm", "protected fixture file")
    base = case.host("rev-parse", "HEAD").stdout.strip()
    case.env = fixture.project_config(DEV_IMAGE="jailbox-test-fedora", READONLY_PATHS_0=protected)
    case.cli("up", timeout=600)
    require(case.git_series("Fedora") >= (2, 54), "Fedora fixture needs Git 2.54 or newer")
    case.git("config", "--local", "user.name", "Permission Hook Fixture")
    case.git("config", "--local", "user.email", "permission-hook@example.invalid")

    def assert_protected():
        case.sandbox("sh", "-c", 'test -f "$1" && test ! -w "$1"', "check", protected)

    def change(contents):
        case.sandbox(
            "sh",
            "-c",
            'chmod u+w "$1" && printf "%s\\n" "$2" > "$1"',
            "change",
            protected,
            contents,
        )

    assert_protected()
    case.shell(
        "mkdir -p .git/hooks && "
        "printf '#!/bin/sh\\n: > .git/project-hook-ran\\n' > .git/hooks/post-commit && "
        "chmod 755 .git/hooks/post-commit"
    )
    case.git("switch", "-qc", "hook-topic")
    change("topic")
    case.git("add", "--", protected)
    case.git("commit", "--no-verify", "-qm", "topic change")
    assert_protected()
    case.sandbox("test", "-f", ".git/project-hook-ran")
    case.sandbox("chmod", "u+w", protected)
    case.git("commit", "--no-verify", "-q", "--amend", "--no-edit")
    assert_protected()

    case.git("switch", "-q", "main")
    assert_protected()
    case.git("checkout", "hook-topic", "--", protected)
    assert_protected()
    case.git("reset", "-q", "--hard", "HEAD")

    case.git("switch", "-qc", "hook-conflict")
    change("opposite")
    case.git("add", "--", protected)
    case.git("commit", "--no-verify", "-qm", "opposite change")
    merge = case.git("merge", "hook-topic", check=False)
    require(
        merge.returncode == 1 and case.git("ls-files", "--unmerged", "--", protected).stdout,
        "expected a merge conflict on the protected file",
    )
    case.sandbox("test", "-w", protected)
    change("resolved")
    case.git("add", "--", protected)
    case.git("commit", "--no-verify", "-qm", "resolve merge")
    assert_protected()

    case.git("switch", "-qc", "hook-rebase", "main")
    case.git("commit", "-q", "--allow-empty", "-m", "rebase test")
    # Make the file writable after the last replayed commit to check post-rewrite.
    case.git("rebase", "--exec", f"chmod u+w {protected}", "hook-topic")
    assert_protected()
    case.git("switch", "-q", "main")
    case.git("pull", "--ff-only", ".", "hook-topic")
    assert_protected()
    case.git("reset", "-q", "--hard", base)
    case.git("switch", "-qc", "hook-merge")
    case.git("commit", "-q", "--allow-empty", "-m", "distinct parent")
    case.git("merge", "--no-edit", "hook-topic")
    assert_protected()
    # A fresh container must undo the previous policy in the retained
    # clone. With no home setup script, only container startup does this.
    case.cli("stop")
    case.env = fixture.project_config(DEV_IMAGE="jailbox-test-fedora")
    case.cli("up", timeout=600)
    case.sandbox("test", "-w", protected)

    # Default hooks leave a manual change alone. Reusing the running
    # container must repair it through the separate management command.
    case.sandbox("chmod", "u-w", protected)
    case.git("commit", "--allow-empty", "--no-verify", "-qm", "default permissions")
    assert_protected()
    case.cli("up", timeout=600)
    case.sandbox("test", "-w", protected)
    case.cli("--clean")
