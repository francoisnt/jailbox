"""Deliberately malformed public-command responses for the PTY observer."""

import os
import sys

if not (os.isatty(0) and os.isatty(1)):
    sys.exit(99)
sys.stdout.write(sys.argv[1])
sys.stderr.write(sys.argv[2])
sys.exit(int(sys.argv[3]))
