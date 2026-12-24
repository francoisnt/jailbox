# Apply the latest available dependency updates locally.
update:
    @python3 scripts/lib/apply_updates.py

# Select a version and start the release workflow.
[positional-arguments]
release *args:
    @bash scripts/release.sh "$@"
