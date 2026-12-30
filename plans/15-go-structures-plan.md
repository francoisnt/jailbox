# 15. Clearer Go structures

## Intent

Start after investigation 14.1 and complete this plan before v0.6.0. Make core's Go code easier to read and harder to misuse. Behavior does not change. [R1](#r1-types)

### Required outcomes

1. Related values are grouped in named types instead of long lists of strings.
2. The private value the frontend passes to core has a documented name and one declaration used by both programs.

### Acceptance

All six gates pass without weakening existing test expectations. Commands, output, resource names, saved state and compatibility checks stay the same, so an existing sandbox still opens after the update.

### Non-goals

Do not rewrite every structure or change package boundaries. Plan 17.2 removes the remaining v0.5.2 support.

## Implementation detail

Start with `machine` and `launch` in core's `commands` package, then review other structures with many string fields. Replace `_JAILBOX_LAUNCH_CHECK` with the shared declaration. Change only code that becomes easier to read.

### Design rationale

#### R1. Types

Fields such as `dev, proxy, network, home, generation` are all plain strings, so the compiler cannot catch two being swapped. Grouping them documents what belongs together. Doing this before the release puts it under the same final VM assessment as the other changes. The cost is more core code to review before users see a benefit.
