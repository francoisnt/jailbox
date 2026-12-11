"""Temporary before/after measurement of attachment in the relay gate."""

import os
from pathlib import Path
import re
from statistics import median
from tempfile import TemporaryDirectory
from time import monotonic

from relay_fixture import ROOT, FixtureError, Interrupted, write_file


TRACE_LINE = re.compile(r"^\++ ([0-9]+\.[0-9]{6}) ([0-9]+) (.+):([0-9]+)\t")


def profile_trace(case, label):
    fixture = case.fixture
    checkout = ROOT / "src"
    install = Path(case.env["JAILBOX_INSTALL_DIR"])
    sources = {str(fixture.root / "bin/jailbox"): "src/jailbox"}
    for path in (checkout / "jailbox", checkout / "public-api.sh", *checkout.glob("host/**/*.sh")):
        sources[str(path)] = sources[str(install / path.relative_to(checkout))] = str(
            path.relative_to(ROOT)
        )

    # Keep expanded arguments in the disposable fixture. Publish only trace
    # metadata for known sources, so even the live forwarding proof is omitted.
    with TemporaryDirectory(dir=fixture.root) as scratch:
        raw = write_file(Path(scratch) / "raw", "")
        startup = write_file(
            Path(scratch) / "bash-env",
            'if exec {BASH_XTRACEFD}>>"$JAILBOX_ATTACH_TRACE"; then\n'
            "    PS4='+ ${EPOCHREALTIME} ${BASHPID} ${BASH_SOURCE[0]}:${LINENO}'$'\t'\n"
            "    set -x\n"
            "fi\n",
        )
        # The checkout-installed executable is itself Bash. BASH_ENV sets up
        # the trace before its first line and in Bash children inheriting it.
        env = dict(case.env, BASH_ENV=str(startup), JAILBOX_ATTACH_TRACE=str(raw))
        result = fixture.jailbox(case.project, "exec", "true", env=env, check=False, timeout=30)
        if result.returncode:
            fixture.log(f"{label} trace command exited {result.returncode}")

        records = []
        core_exec = False
        with raw.open(encoding="utf-8", errors="replace") as stream:
            for line in stream:
                match = TRACE_LINE.match(line)
                if match and (source := sources.get(match[3])):
                    records.append(f"{match[1]} {match[2]} {source}:{match[4]}\n")
                    core_exec |= source == "src/host/core/commands/exec.sh"
        if not core_exec:
            raise FixtureError("trace did not reach the core exec handler")
        report = "# epoch_seconds bash_pid source:line\n" + "".join(records)
        fixture.check_auth_output(report)
        write_file(fixture.log_dir / f"{label}.xtrace", report)


def measure_attach(case, name, *, egress):
    fixture = case.fixture
    label = f"attach-{name}"
    try:
        fixture.log(f"{label} egress={'enabled' if egress else 'disabled'} CPUs={os.cpu_count()}")
        for command in (("podman", "--version"), ("bash", "--version"), ("ssh", "-V")):
            fixture.run(*command, timeout=10, check=False)

        durations = []
        for sample in range(1, 26):
            start = monotonic()
            result = case.sandbox("true", timeout=30, check=False)
            elapsed = monotonic() - start
            fixture.log(f"{label} sample {sample:02}/25 {elapsed:.6f}s exit={result.returncode}")
            if result.returncode == 0:
                durations.append(elapsed)
        if len(durations) == 25:
            fixture.log(
                f"{label} min={min(durations):.6f}s median={median(durations):.6f}s "
                f"max={max(durations):.6f}s"
            )
        else:
            fixture.log(f"{label} measurement incomplete ({len(durations)}/25 succeeded)")
    except Interrupted:
        raise
    except (FixtureError, OSError) as error:
        fixture.log(f"{label} measurement failed ({type(error).__name__})")

    try:
        profile_trace(case, label)
    except Interrupted:
        raise
    except (FixtureError, OSError) as error:
        fixture.log(f"{label} trace failed: {error}")
