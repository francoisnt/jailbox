#!/bin/bash
# Exercise the host bridge with network inspection records in both name and ID form.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=tests/lib/core.sh
source "$ROOT/tests/lib/core.sh" "$ROOT/src"

id=$(printf '%064d' 3)
name=test-dev
network=test-network
external=''
address=''
status=running
running=true
endpoint=$id
attachment=test-network
extra=''
network_created='2026-01-01T00:00:00Z'
container_created='2026-01-02T00:00:00Z'
inspect_failed=false

check() {
    local dev net outside map result
    local hardening='"Pod":"","EffectiveCaps":[],"BoundingCaps":[],"HostConfig":{"ReadonlyRootfs":true,"Privileged":false,"CapAdd":[],"Devices":[],"SecurityOpt":["no-new-privileges"],"PidMode":"","IpcMode":"private","UTSMode":"","NetworkMode":"bridge","Tmpfs":{"/tmp":"","/run":""}}'
    printf -v map '"%s":{"NetworkID":"%s","IPAddress":"%s"}%s' "$attachment" "$endpoint" "$address" "$extra"
    printf -v dev '{"Name":"%s","Created":"%s","State":{"Status":"%s","Running":%s},"NetworkSettings":{"Networks":{%s}},%s}' \
        "$name" "$container_created" "$status" "$running" "$map" "$hardening"
    printf -v net '{"Data":{"name":"%s","id":"%s","created":"%s"}}' "$network" "$id" "$network_created"
    [[ "$inspect_failed" = false ]] || net='{"Error":"failed inspection"}'
    printf -v outside '{"Data":{"name":"%s","id":"%s","created":"%s"}}' "$external" "$id" "$network_created"
    result=$(fixture_operation container-policy "$name" "$network" "$external" 10.0.0.2 structure \
        <<< "{\"Containers\":{\"$name\":{\"Data\":$dev}},\"Networks\":{\"$network\":$net,\"$external\":$outside}}") || return 1
    [[ "$result" = ok ]]
}

check
endpoint=$network
check
status=exited running=false endpoint=''
check
status=running running=true
for scenario in running_empty wrong_id missing extra recreated; do
    if (
        endpoint=$id
        case "$scenario" in
            running_empty) endpoint='' ;;
            wrong_id) endpoint=$(printf '%064d' 4) ;;
            missing) attachment=another-network ;;
            extra) extra=',"extra":{}' ;;
            recreated) endpoint=$network; network_created='2026-01-03T00:00:00Z' ;;
        esac
        check
    ) >/dev/null 2>&1; then
        printf 'FAIL: accepted %s network attachment\n' "$scenario" >&2
        exit 1
    fi
done
name=test-proxy
external=test-external
extra=',"test-external":{"NetworkID":"test-external"}'
endpoint=$id
address=10.0.0.2
check
for scenario in proxy_address invalid_created inspect_failure; do
    if (
        case "$scenario" in
            proxy_address) address=10.0.0.3 ;;
            invalid_created) container_created=invalid ;;
            inspect_failure) inspect_failed=true ;;
        esac
        check
    ) >/dev/null 2>&1; then
        printf 'FAIL: accepted %s\n' "$scenario" >&2
        exit 1
    fi
done
echo 'Network attachment identity tests passed'
