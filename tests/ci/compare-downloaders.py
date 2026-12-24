"""Run at the end of runtime or editor on a disposable Linux CI runner with prepared images."""

import os
from pathlib import Path
import shutil
import subprocess
import sys
from tempfile import TemporaryDirectory

ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(ROOT / "tests/lib"))
from image_sessions import run, session


def replace(path, old, new):
    source = path.read_text()
    if source.count(old) != 1:
        raise RuntimeError(f"comparison needs updating for {path.name}")
    path.write_text(source.replace(old, new))


def copy_checkout(dest):
    for directory in ("src", "scripts", "tests"):
        shutil.copytree(
            ROOT / directory,
            dest / directory,
            symlinks=True,
            ignore=shutil.ignore_patterns("libexec", ".env", ".env.*", "__pycache__"),
        )
    shutil.copyfile(ROOT / "Containerfile", dest / "Containerfile")
    # Both synchronization and the readiness observer call this function.
    # Keep the SSH transport, managed network and all other checks identical.
    replace(
        dest / "src/container/internal/downloader/settings.go",
        "return syncFiles(args, check, os.Rename)",
        "return nil",
    )
    subprocess.run(["bash", "scripts/build-programs.sh", "--local"], cwd=dest, check=True)


def editor(dest):
    # Capture evidence before reopen/switch or cleanup destroys the backend.
    replace(
        dest / "tests/e2e/editor-smoke.sh",
        'capture_editor_server_cache "$project_dir" "$stage" "$ctr"',
        r"""capture_editor_server_cache "$project_dir" "$stage" "$ctr"
            echo "Backend download evidence for $stage"
            grep -riE 'download|wget|curl|fallback|local server' "$(jailbox_editor_user_data "$project_dir")/logs" "$JAILBOX_TEST_EDITOR_LOG_DIR" | tail -80 || true
            if [[ $stage == egress ]]; then podman logs "$ctr-proxy" 2>&1 | tail -150; fi
            # The normal gate already exercised reopen and editor workflows.
            test_phase_begin cleanup || return 1
            cleanup_successful_stage "$project_dir" "$ctr" || return 1
            project_dir=""
            return 0""",
    )
    env = dict(os.environ, JAILBOX_EDITOR_COLD_BOOTSTRAP="1")
    for name in list(env):
        if name.startswith(("JAILBOX_TEST_RUN_", "JAILBOX_TEST_LOG_")):
            del env[name]
    try:
        subprocess.run(["bash", "tests/e2e/editor-smoke.sh"], env=env, cwd=dest, check=True)
    finally:
        logs = dest / "testlog"
        if logs.exists():
            shutil.copytree(logs, ROOT / "testlog/downloader-comparison/editor", dirs_exist_ok=True)


def headless(root):
    with session() as case:
        case.build(
            "FROM localhost/jailbox-test-debian\nRUN apt-get update && apt-get install -y wget\n"
        )
        cli = root / "src/jailbox"
        config = case.project / "jailbox.conf"

        def launch(filtered):
            config.write_text(
                f"DEV_IMAGE={case.tag}\nGIT_RELAY=off\n"
                + ("EGRESS_ALLOW=api.ipify.org\n" if filtered else "")
            )
            run(cli, "--no-editor", cwd=case.project)

        def remote(command):
            return run(
                "podman", "exec", "--env", "HOME=/home/jailbox", case.name, "sh", "-ec", command
            ).stdout

        def access(label):
            result = run(cli, "exec", "--", "true", cwd=case.project, check=False)
            print(label, "exec", result.returncode, result.stderr.decode()[-300:])
            shell = run(
                sys.executable,
                root / "tests/lib/shell-terminal.py",
                "--cwd",
                case.project,
                "--output",
                case.project / "shell",
                "--",
                cli,
                "shell",
                check=False,
            )
            print(
                label, "shell", shell.returncode, (case.project / "shell.stderr").read_text()[-300:]
            )
            retry = run(cli, "--no-editor", cwd=case.project, check=False)
            print(label, "launch", retry.returncode, retry.stderr.decode()[-300:])

        for filtered in (True, False):
            launch(filtered)
            print("Preference checks, filtering", filtered, flush=True)
            remote("""cd "$HOME"
rm -f .curlrc .wgetrc
echo '# personal' > personal
ln -s personal .curlrc
ln -s personal .wgetrc""")
            access("symlinks")
            remote("""cd "$HOME"
test "$(cat personal)" = '# personal'
for file in .curlrc .wgetrc; do
 test "$(readlink "$file")" = personal
 rm "$file"
 echo '# >>> jailbox managed proxy >>>' > "$file"
done""")
            access("malformed blocks")
            remote("""cd "$HOME"
echo 'user-agent = personal' > .curlrc
echo 'user_agent = personal' > .wgetrc""")
            run(cli, "stop", cwd=case.project)
        for filtered in (False, True, False, True):
            launch(filtered)
            remote('grep personal "$HOME/.curlrc" && grep personal "$HOME/.wgetrc"')
            for args in (
                [
                    "curl",
                    "-fsS",
                    "--max-time",
                    "12",
                    "-o",
                    "/dev/null",
                    "-w",
                    "%{remote_ip}:%{remote_port}",
                ],
                ["wget", "-S", "-T", "12", "-t", "1", "-O", "/dev/null"],
            ):
                for host in ("api.ipify.org", "example.com"):
                    result = run(
                        cli,
                        "exec",
                        "--",
                        *args,
                        "https://" + host + "/",
                        cwd=case.project,
                        check=False,
                    )
                    print(
                        filtered,
                        host,
                        args[0],
                        result.returncode,
                        result.stdout.decode(),
                        result.stderr.decode()[:400],
                    )
            if filtered:
                logs = run("podman", "logs", case.name + "-proxy")
                print((logs.stdout + logs.stderr).decode()[-2500:])
                # Model a retained home from an older release in the no-block run too.
                remote("""cd "$HOME"
for file in .curlrc .wgetrc; do
 if ! grep -q '>>> jailbox' "$file"; then
  echo '# >>> jailbox managed proxy >>>' >> "$file"
  if test "$file" = .curlrc; then echo 'proxy = "http://127.0.0.1:1"' >> "$file"
  else echo 'https_proxy = http://127.0.0.1:1' >> "$file"; fi
  echo '# <<< jailbox managed proxy <<<' >> "$file"
 fi
done""")
            else:
                print("retained settings", remote('cat "$HOME/.curlrc" "$HOME/.wgetrc"'))
            run(cli, "stop", cwd=case.project)


if __name__ == "__main__":
    if sys.argv[1:] not in (["runtime"], ["editor"]):
        raise SystemExit("choose the completed CI job (runtime or editor)")
    with TemporaryDirectory() as directory:
        checkout = Path(directory)
        copy_checkout(checkout)
        if sys.argv[1] == "runtime":
            print("Managed files", flush=True)
            headless(ROOT)
            print("Session variables alone", flush=True)
            headless(checkout)
        else:
            editor(checkout)
