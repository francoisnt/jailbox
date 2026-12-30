# Prepare embedded files and build the checkout commands.
build:
    @bash scripts/build-programs.sh

# Apply the latest available dependency updates locally.
update:
    @python3 scripts/lib/pin_updates.py

# Select a version and start the release workflow.
[positional-arguments]
release *args:
    @python3 scripts/release.py "$@"
