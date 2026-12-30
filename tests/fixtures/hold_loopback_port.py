"""Seed a stored SSH port and hold it on IPv4 without reuse or listening."""

from pathlib import Path
import socket
import subprocess
import sys


with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as holder:
    # A new port avoids TIME_WAIT from earlier SSH checks.
    holder.bind(("127.0.0.1", 0))
    port = holder.getsockname()[1]
    Path(sys.argv[1]).write_text(f"{port}\n")
    print(f"Busy-port fixture holds SSH port {port}", flush=True)
    sys.exit(subprocess.call(sys.argv[2:]))
