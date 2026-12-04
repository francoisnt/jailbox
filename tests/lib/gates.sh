#!/bin/bash
# Ordered test gates, shared by the runner and CI setup logging.
# Keep this declaration compatible with Bash 3.2 for macOS CI setup.
# shellcheck disable=SC2034 # Used by sourcing scripts.
ALL_GATES=(lint portable runtime matrix editor relay)
