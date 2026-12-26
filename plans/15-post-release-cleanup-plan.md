# 15. Cleanup after v0.6.0

## Intent

Start after v0.6.0 is published. Remove the code that exists only to read v0.5.2, and give the Go code clearer types. Behavior does not change. [R1](#r1-timing)

### Required outcomes

1. Nothing reads Bash declarations, the file paths used only by releases before v0.6.0, or the compatibility history's Bash column. [R1](#r1-timing)
2. Related values in Go are grouped in named types instead of long lists of strings. The private value the frontend passes to core has a documented name and one declaration. [R2](#r2-go-shapes)

### Acceptance

All six gates pass. Release notes, the API comparison and the daily release check work with v0.6.0 as the newest release. The published compatibility history has the current header before its older reader is removed.

## Implementation detail

- In `apidiff`, remove `legacy`, its v0.5.2 test data and tests, and the rule for commands moving from jailbox to jailcore.
- Remove older paths from `SHIPPED_PATHS` in `release_notes.py`, the v0.5.2 exception in the release check planner and the dropped column in `parse_rows` in `compatibility_history.py`.
- Start the type changes with `machine` and `launch` in core's `commands` package, then review other structures with many string fields. Replace `_JAILBOX_LAUNCH_CHECK` with one shared declaration used by both programs. Change only code that becomes easier to read.

### Design rationale

#### R1. Timing

The v0.6.0 release compares itself with v0.5.2, so this code must work until v0.6.0 is published.

#### R2. Go shapes

Fields such as `dev, proxy, network, home, generation` are all plain strings, so the compiler cannot catch two being swapped. Grouping them documents what belongs together. Users gain nothing directly, so this does not delay the release. Rewriting every structure would add review work without that benefit.
