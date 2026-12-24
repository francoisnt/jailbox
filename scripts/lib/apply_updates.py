"""Prepare pin edits in memory, then regenerate and check the tracked outputs."""

from contextlib import contextmanager, ExitStack
from pathlib import Path
import re
import signal
import subprocess
import sys

from dependency_sources import plan_updates
from dependency_updates import format_update

ROOT = Path(__file__).resolve().parents[2]
PINS = "versions.env"
MODULE = "src/go.mod"
IMAGE = "Containerfile"
GENERATOR = ["bash", "scripts/gen-tested-matrix.sh"]


def replace_once(text, pattern, replacement, message):
    updated, count = re.subn(pattern, replacement, text, flags=re.MULTILINE)
    if count != 1:
        raise ValueError(message)
    return updated


def update_module(text, series):
    text = replace_once(
        text,
        r"^([ \t]*go[ \t]+)\S+",
        rf"\g<1>{series}",
        "could not update the go directive in src/go.mod",
    )
    # An older toolchain adds nothing once the go directive requires a newer series.
    minor = int(series.split(".")[1])
    return re.sub(
        r"(?m)^[ \t]*toolchain[ \t]+go1\.(0|[1-9][0-9]*)(?![0-9]).*(?:\n|$)",
        lambda match: "" if int(match[1]) < minor else match[0],
        text,
    )


def prepare(values):
    edits = {}
    pins = (ROOT / PINS).read_text(encoding="utf-8")
    for key, value in values.items():
        if key == "GO_SERIES":
            edits[MODULE] = update_module((ROOT / MODULE).read_text(encoding="utf-8"), value)
            edits[IMAGE] = replace_once(
                (ROOT / IMAGE).read_text(encoding="utf-8"),
                r"golang:[0-9]+\.[0-9]+-trixie",
                f"golang:{value}-trixie",
                "could not find one golang image in Containerfile",
            )
        else:
            pins = replace_once(
                pins,
                rf'^{key}=(?:"[^"\n]*"|[^"\s#]*)(?=[ \t]*(?:#|$))',
                f'{key}="{value}"',
                f"could not find one {key} line in versions.env",
            )
            edits[PINS] = pins
    return edits


def clean_files():
    outputs = subprocess.check_output([*GENERATOR, "--outputs"], cwd=ROOT, text=True).splitlines()
    if not outputs or not all(outputs):
        raise ValueError("generator returned no output paths")
    files = [PINS, MODULE, IMAGE, *outputs]
    if subprocess.run(
        ["git", "ls-files", "--error-unmatch", "--", *files], cwd=ROOT, stdout=subprocess.DEVNULL
    ).returncode:
        raise ValueError(f"{' '.join(files)} must all be tracked by Git.")
    # A staged change can hide behind a worktree copy identical to HEAD.
    for options in (["--cached"], []):
        if subprocess.run(["git", "diff", "--quiet", *options, "--", *files], cwd=ROOT).returncode:
            raise ValueError(
                f"commit or stash your staged or unstaged changes to {' '.join(files)} first."
            )
    return files


@contextmanager
def rollback_on_failure(files):
    signals = (signal.SIGINT, signal.SIGTERM, signal.SIGHUP)

    def cancel(signum, frame):
        raise SystemExit(128 + signum)

    with ExitStack() as handlers:
        for sig in signals:
            previous = signal.signal(sig, cancel)
            handlers.callback(signal.signal, sig, previous)
        try:
            yield
        except BaseException:
            # Git inherits ignored signals, so another Ctrl-C cannot interrupt recovery.
            for sig in signals:
                signal.signal(sig, signal.SIG_IGN)
            try:
                subprocess.run(["git", "checkout", "--", *files], cwd=ROOT, check=True)
            except (OSError, subprocess.CalledProcessError) as error:
                print(
                    f"Error: undoing the update failed ({error}). Restore {' '.join(files)} from Git.",
                    file=sys.stderr,
                )
            else:
                print("Error: update failed and the changes were undone.", file=sys.stderr)
            raise


def apply_updates(values):
    files = clean_files()
    edits = prepare(values)
    with rollback_on_failure(files):
        for path, text in edits.items():
            (ROOT / path).write_text(text, encoding="utf-8")
        # Bash writes the outputs itself. On cancellation run() kills and reaps
        # that writer before the context manager restores the files.
        for mode in ("--write", "--check"):
            subprocess.run([*GENERATOR, mode], cwd=ROOT, check=True)
    print(f"Applied {format_update(values)} and regenerated the derived files.")


if __name__ == "__main__":
    # just update applies the entire plan in one operation.
    try:
        if updates := plan_updates():
            apply_updates(updates)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        sys.exit(f"Error: {error}")
