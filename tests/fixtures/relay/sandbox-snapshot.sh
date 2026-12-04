#!/bin/bash
# Read-only observation of the disposable sandbox checkout, through jailbox exec.
set -euo pipefail
export GIT_OPTIONAL_LOCKS=0
git symbolic-ref HEAD
git rev-parse HEAD
git for-each-ref --format='%(refname) %(objectname)'
git ls-files --stage
git status --porcelain=v1 --untracked-files=all
git remote -v
# Include ignored/untracked files and empty directories, not the private Git
# database's caches and bookkeeping. The fixture uses ordinary filenames.
find . -path ./.git -prune -o -print | LC_ALL=C sort
find . -path ./.git -prune -o -type f -print0 | LC_ALL=C sort -z | xargs -0 -r sha256sum
