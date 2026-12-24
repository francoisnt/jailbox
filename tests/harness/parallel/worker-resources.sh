#!/bin/bash
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)
# shellcheck source=scripts/lib/worker-resources.sh
source "$ROOT/scripts/lib/worker-resources.sh"
unset JAILBOX_TEST_JOB_LIMIT
[[ $(worker_budget 8 8388608 1 1572864 524288 16) = 5 ]]
[[ $(worker_budget 2 8388608 1 1572864 524288 16) = 2 ]]
[[ $(worker_budget 64 67108864 1 262144 524288 16) = 16 ]]
[[ $(worker_budget 8 0 1 262144 524288 16) = 1 ]]
[[ $(worker_budget 8 524287 1 262144 524288 16) = 1 ]]
if worker_budget bad 0 1 1 0 16; then exit 1; fi
worker_host_resources() { printf '8|8388608\n'; }
[[ $(worker_tool_budget lint) = 5 ]]
[[ $(worker_tool_budget portable) = 8 ]]
[[ $(worker_tool_budget runtime) = 3 ]]
[[ $(worker_tool_budget editor) = 1 ]]
[[ $(JAILBOX_TEST_JOB_LIMIT=1 worker_tool_budget lint) = 1 ]]
[[ $(JAILBOX_TEST_JOB_LIMIT=3 worker_tool_budget portable) = 3 ]]
if JAILBOX_TEST_JOB_LIMIT=bad worker_tool_budget lint; then exit 1; fi
memory=$(worker_macos_memory <<'VM'
Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               100.
Pages active:                             999.
Pages inactive:                           200.
Pages speculative:                         10.
VM
)
[[ "$memory" = 4960 ]]
[[ $(worker_macos_memory <<< 'unknown') = 0 ]]
printf 'PASS: workload budgets, CPU/memory bounds, nesting limit, and macOS page accounting\n'

TEST_ROOT=$(mktemp -d)
trap 'rm -rf "$TEST_ROOT"' EXIT
pass() { printf 'PASS: %s\n' "$TEST_CASE"; }
TEST_CASE='automatic worker count obeys CPU, memory, reserve and bounds'
[[ $(lifecycle_worker_budget 16 $((64 * 1048576))) = 8 ]]
[[ $(lifecycle_worker_budget 32 $((16 * 1048576))) = 7 ]]
[[ $(lifecycle_worker_budget 64 $((128 * 1048576))) = 16 ]]
[[ $(lifecycle_worker_budget 1 0) = 1 ]]
[[ $(lifecycle_worker_budget 8 $((5 * 1048576 - 1))) = 1 ]]
[[ $(lifecycle_worker_budget 8 $((9 * 1048576))) = 4 ]]
pass

TEST_CASE='resource detection respects affinity and nested cgroup headroom'
proc="$TEST_ROOT/proc"
cgroup="$TEST_ROOT/cgroup"
mkdir -p "$proc/self" "$cgroup/parent/child"
printf 'MemAvailable: 67108864 kB\n' > "$proc/meminfo"
printf '0::/parent/child\n' > "$proc/self/cgroup"
printf 'max 100000\n' > "$cgroup/parent/child/cpu.max"
printf '600000 100000\n' > "$cgroup/parent/cpu.max"
printf 'max\n' > "$cgroup/parent/child/memory.max"
printf '%s\n' "$((12 * 1073741824))" > "$cgroup/parent/memory.max"
printf '%s\n' "$((2 * 1073741824))" > "$cgroup/parent/memory.current"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = "6|$((10 * 1048576))" ]]
[[ $(worker_linux_resources "$proc" "$cgroup" 2) = "2|$((10 * 1048576))" ]]
printf '150000 100000\n' > "$cgroup/cpu.max"
printf '%s\n' "$((8 * 1073741824))" > "$cgroup/memory.max"
printf '%s\n' "$((4 * 1073741824))" > "$cgroup/memory.current"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = "1|$((4 * 1048576))" ]]
printf 'MemAvailable: 1048576 kB\n' > "$proc/meminfo"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|1048576' ]]
pass

TEST_CASE='unknown resource data and exhausted cgroups select one worker'
printf 'unknown\n' > "$proc/meminfo"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|0' ]]
printf 'MemAvailable: 67108864 kB\n' > "$proc/meminfo"
printf '%s\n' "$((9 * 1073741824))" > "$cgroup/memory.current"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|0' ]]
printf 'garbage\n' > "$cgroup/memory.max"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|0' ]]
printf '0::/../../outside\n' > "$proc/self/cgroup"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|0' ]]
printf '2:memory:/legacy\n' > "$proc/self/cgroup"
[[ $(worker_linux_resources "$proc" "$cgroup" 16) = '1|0' ]]
pass
