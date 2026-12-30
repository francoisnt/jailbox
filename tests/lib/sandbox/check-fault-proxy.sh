#!/bin/bash
set -euo pipefail
[[ "${http_proxy:-}" = "$1" && "${https_proxy:-}" = "$1" ]]
response=$(curl -q -s --connect-timeout 3 --max-time 8 -o /dev/null -w "%{http_code}" http://jailbox-fault-check.invalid/) &&
test "$response" = 403
