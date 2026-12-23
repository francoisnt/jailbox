#!/bin/bash
# Exercise host callers with real payloads across simulated transport boundaries.
set -euo pipefail
ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
# shellcheck source=src/host/core/configuration/helpers.sh
source "$ROOT/src/host/core/configuration/helpers.sh"
# shellcheck source=src/host/core/configuration/version.sh
source "$ROOT/src/host/core/configuration/version.sh"
# shellcheck source=src/host/core/resources/ssh.sh
source "$ROOT/src/host/core/resources/ssh.sh"
# shellcheck source=src/host/core/checks/attachment.sh
source "$ROOT/src/host/core/checks/attachment.sh"
# shellcheck source=src/host/core/resources/container.sh
source "$ROOT/src/host/core/resources/container.sh"
# shellcheck source=src/host/core/resources/proxy.sh
source "$ROOT/src/host/core/resources/proxy.sh"
# shellcheck source=src/host/core/resources/downloader.sh
source "$ROOT/src/host/core/resources/downloader.sh"
# shellcheck source=src/host/core/commands/connection-info.sh
source "$ROOT/src/host/core/commands/connection-info.sh"
# shellcheck source=src/host/core/checks/compatibility.sh
source "$ROOT/src/host/core/checks/compatibility.sh"
tmp=$(mktemp -d)
trap 'rm -rf -- "$tmp"' EXIT
fail() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
die() { printf '%s\n' "$*" >&2; exit 1; }
refuse_sandbox() { die "$@"; }
SCRIPT_DIR=$ROOT/src
LAUNCH_CONVERGING=false
EGRESS_ALLOW=(example.com)
NETWORK_NAME=fixture-net
PROXY_NAME=fixture-proxy
declare -A NETWORK_STATE=([proxy_url]=http://10.0.0.2:8888)
transport_status=0
mkdir "$tmp/bin"
cat > "$tmp/bin/awk" <<'AWK'
#!/bin/sh
exec "$REAL_AWK" -f - "$PROXY_ROUTES"
AWK
cat > "$tmp/bin/nc" <<'NC'
#!/bin/sh
printf 'probe\n' >> "$PROXY_CALLS"
cat >/dev/null
printf 'HTTP/1.0 403 Forbidden\r\n\r\n'
NC
chmod 755 "$tmp/bin/"*
export REAL_AWK PROXY_ROUTES="$tmp/routes" PROXY_CALLS="$tmp/probes"
REAL_AWK=$(command -v awk)
RESOURCE_PROXY_GATEWAY=10.89.0.1
podman() {
    printf 'exec\n' >> "$tmp/calls"
    [[ "$1 $2 $3 $5 $6 $7" = "exec -i -e $PROXY_NAME sh -c" ]] || return 99
    [[ "$transport_status" = 0 ]] || return "$transport_status"
    env "PATH=$tmp/bin:$PATH" "$4" sh -c "$8" "${@:9}"
}
export -f podman
export tmp PROXY_NAME transport_status
printf '#!%s\npodman "$@"\n' "$BASH" > "$tmp/podman"
chmod 755 "$tmp/podman"
export PATH="$tmp:$PATH"
printf 'Iface Destination Gateway\neth0 00000000 0100590A\n' > "$tmp/routes"
validate_proxy_ready
[[ $(wc -l < "$tmp/calls") = 1 ]] || fail 'healthy proxy did not complete both checks'

for scenario in bad-route transport missing directory; do
    : > "$tmp/calls"
    : > "$tmp/probes"
    if (
        case "$scenario" in
            bad-route) printf 'Iface Destination Gateway\neth0 00000000 0200590A\n' > "$tmp/routes" ;;
            transport)
                printf 'Iface Destination Gateway\neth0 00000000 0100590A\n' > "$tmp/routes"
                transport_status=125
                ;;
            missing|directory)
                SCRIPT_DIR="$tmp/$scenario"
                mkdir -p "$SCRIPT_DIR/container/checks"
                ln -s "$ROOT/src/libexec" "$SCRIPT_DIR/libexec"
                if [[ "$scenario" = directory ]]; then mkdir "$SCRIPT_DIR/container/checks/proxy-route.awk"; fi
                ;;
        esac
        validate_proxy_ready
    ) > "$tmp/output" 2>&1; then fail "accepted $scenario proxy check"; fi
    [[ ! -s "$tmp/probes" ]] || fail 'denial probe ran after failed route preparation or validation'
    case "$scenario" in
        missing|directory)
            [[ ! -s "$tmp/calls" ]] || fail 'remote execution followed missing local payload'
            grep -Fq 'repair the jailbox installation' "$tmp/output" || fail 'missing local repair guidance'
            ;;
        *) grep -Fq 'proxy external default route is not ready' "$tmp/output" || fail 'missing route refusal' ;;
    esac
done

printf 'PASS: streamed validation preserves refusal sequencing and transport status\n'
