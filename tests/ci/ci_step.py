#!/usr/bin/env python3
"""Stream setup diagnostics to the console and the gate's always-uploaded artifact."""

import argparse
from pathlib import Path
import re
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "lib"))
from gates import GATES
from runner_log import ROOT, timestamp
from workers import Cancellation


class Transcript:
    def __init__(self, log):
        self.log = log

    def line(self, data):
        record = timestamp(data) + b"\n"
        for stream in (self.log, sys.stdout.buffer):
            stream.write(record)
            stream.flush()


def capture(gate, step, command):
    directory = ROOT / "testlog/ci-setup" / gate
    directory.mkdir(parents=True, exist_ok=True)
    cancellation = Cancellation()
    cancellation.install()
    with (directory / f"{step}.log").open("wb") as log:
        transcript = Transcript(log)
        try:
            cancellation.run(transcript, command)
        except subprocess.CalledProcessError as error:
            sys.exit(error.returncode if error.returncode > 0 else 128 - error.returncode)
        except OSError as error:
            transcript.line(str(error).encode())
            sys.exit(1)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("gate", choices=GATES)
    parser.add_argument("step")
    parser.add_argument("command", nargs=argparse.REMAINDER)
    args = parser.parse_args()
    if not re.fullmatch("[a-z0-9-]+", args.step) or not args.command:
        parser.error("expected a step name and a command")
    capture(args.gate, args.step, args.command)
