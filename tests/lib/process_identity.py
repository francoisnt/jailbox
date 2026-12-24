"""Observe a fixture process without mistaking PID reuse for survival."""

from pathlib import Path


def running_identity(pid):
    try:
        fields = Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()
    except (FileNotFoundError, ProcessLookupError):
        # ENOENT and ESRCH are both possible races against process exit.
        return None
    # A zombie is already exited. Other observation failures must propagate.
    if not fields[19].isascii() or not fields[19].isdecimal():
        raise ValueError("malformed process start time")
    return fields[19] if fields[0] != "Z" else None


def identities_gone(identities):
    return all(running_identity(pid) != start for pid, start in identities)
