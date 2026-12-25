"""UTC test transcripts and the outer runner's compact console display."""

from datetime import datetime, timezone
import os
from pathlib import Path
import re
import shutil
import sys


ROOT = Path(__file__).resolve().parents[2]
LOG_ROOT = os.fsencode(os.environ.get("JAILBOX_TEST_LOG_ROOT") or ROOT)
ROOT_REFERENCE = re.compile(re.escape(LOG_ROOT) + rb"(?=$|[ \"':)\t])")
STAMP = re.compile(rb"\s*\[\d{4}-\d{2}-\d{2}T(\d{2}:\d{2}:\d{2})Z\] ?")
CLEAR = b"\r\033[2K"


def timestamp(line):
    line = ROOT_REFERENCE.sub(b".", line.replace(LOG_ROOT + b"/", b""))
    if STAMP.match(line):
        return line
    return datetime.now(timezone.utc).strftime("[%Y-%m-%dT%H:%M:%SZ] ").encode() + line


def run_directory(root):
    existing = os.environ.get("JAILBOX_TEST_RUN_DIR")
    if existing and os.environ.get("JAILBOX_TEST_RUN_REPOSITORY") == str(root):
        return Path(existing)
    now = datetime.now(timezone.utc)
    path = root / "testlog" / (now.strftime("%Y-%m-%d_%H-%M-%S.%f")[:-3] + "Z")
    path.mkdir(parents=True)  # Refuse collisions between invocations.
    os.environ.update(JAILBOX_TEST_RUN_REPOSITORY=str(root), JAILBOX_TEST_RUN_DIR=str(path))
    return path


def suite_directory(gate, suite):
    if os.getenv("JAILBOX_TEST_RUN_REPOSITORY") == str(ROOT):
        gate = os.getenv("JAILBOX_TEST_GATE") or gate
    path = run_directory(ROOT) / gate / suite
    path.mkdir(parents=True, exist_ok=True)
    return path


class Log:
    def __init__(self, capture=None, *, nested=False):
        self.nested = nested
        self.capture = capture
        self.terminal = sys.stdout.isatty() and os.environ.get("TERM", "dumb") != "dumb"
        self.progress = b""

    @property
    def interval(self):
        return (
            1
            if self.terminal
            or (self.nested and os.getenv("JAILBOX_TEST_PROGRESS_TERMINAL") == "true")
            else 15
        )

    def __call__(self, text):
        self.line(os.fsencode(text))

    def line(self, line):
        out = sys.stdout.buffer
        if self.nested:
            # The enclosing coordinator owns timestamps and display.
            out.write(line + b"\n")
            out.flush()
            return
        # Only coordinators emit groups. Worker output is already timestamped.
        if line.startswith(b"::group::") or line == b"::endgroup::":
            record = line
        else:
            record = timestamp(line)
        if self.capture:
            self.capture.write(record + b"\n")
            self.capture.flush()
        stamp = STAMP.match(record)
        prefix = b"[" + stamp[1] + b"] " if stamp else b""
        message = record[stamp.end() :] if stamp else record
        if self.progress:
            out.write(CLEAR)
        if message.startswith(b"Progress complete: "):
            self.progress = b""
            message = message.removeprefix(b"Progress complete: ")
            if message:
                out.write(prefix + message + b"\n")
        elif self.terminal and message.startswith(b"Progress: "):
            self.progress = prefix + message.removeprefix(b"Progress: ")
        else:
            out.write(prefix + message + b"\n")
        if self.progress:
            out.write(self.progress)
            if len(self.progress) >= shutil.get_terminal_size().columns:
                out.write(b"\n")
                self.progress = b""
        out.flush()

    def group(self, title, path):
        ci = os.environ.get("GITHUB_ACTIONS") == "true"
        if ci:
            title = title.replace("%", "%25").replace("\r", "%0D").replace("\n", "%0A")
        self(("::group::" if ci else "Details: ") + title)
        try:
            with path.open("rb") as stream:
                for line in stream:
                    self.line(line.removesuffix(b"\n"))
        finally:
            if ci:
                self("::endgroup::")


class Results:
    def __init__(self, gate, log):
        self.gate = gate
        self.log = log
        self.passed = self.failed = 0

    def record(self, name, status, elapsed):
        if status:
            self.failed += 1
        else:
            self.passed += 1
        label = f"{self.gate}/{name}"
        self.log(f"{'FAIL' if status else 'PASS':5} {label:40} {elapsed}s")
