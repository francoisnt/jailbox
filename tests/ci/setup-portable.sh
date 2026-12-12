#!/bin/bash
# Install the lightweight dependencies used by `tests/run portable`.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

# shellcheck source=tests/ci/setup-common.sh
source "$SCRIPT_DIR/setup-common.sh"

install_portable_tools() {
    local packages

    case "$(uname -s)" in
        Darwin)
            command -v brew >/dev/null 2>&1 || {
                echo "Error: Homebrew is required to install portable test dependencies" >&2
                return 1
            }
            HOMEBREW_NO_AUTO_UPDATE=1 brew install bash coreutils findutils shellcheck python
            prepend_path "$(brew --prefix bash)/bin"
            prepend_path "$(brew --prefix coreutils)/libexec/gnubin"
            prepend_path "$(brew --prefix findutils)/libexec/gnubin"
            command -v bash
            bash --version | head -1
            bash -c '(( BASH_VERSINFO[0] > 4 || (BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4) ))' || {
                echo "Error: Bash 4.4 or newer is required" >&2
                return 1
            }
            ;;
        Linux)
            packages=()
            command -v realpath >/dev/null 2>&1 || packages+=(coreutils)
            command -v shellcheck >/dev/null 2>&1 || packages+=(shellcheck)
            command -v python3 >/dev/null 2>&1 || packages+=(python3)
            [[ -x /usr/sbin/sshd ]] || packages+=(openssh-server)
            command -v ssh-agent >/dev/null 2>&1 || packages+=(openssh-client)
            # The current-Bash Linux job also exercises the oldest supported
            # Git, built with HTTPS support from its pinned upstream source.
            if [[ ${GITHUB_ACTIONS:-false} = true && ${BASH_VERSINFO[0]} -ge 5 ]]; then
                packages+=(build-essential libcurl4-openssl-dev libssl-dev zlib1g-dev libexpat1-dev xz-utils)
            fi
            if [[ -n "${packages[*]-}" ]]; then
                remove_unused_apt_sources
                sudo apt-get update
                sudo DEBIAN_FRONTEND=noninteractive apt-get install -y \
                    "${packages[@]+"${packages[@]}"}"
            fi
            # The test starts its own unprivileged loopback sshd. OpenSSH
            # requires this root-owned directory even with PAM disabled.
            [[ -d /run/sshd ]] || sudo install -d -m 0755 /run/sshd
            ;;
        *)
            echo "Error: unsupported portable test host: $(uname -s)" >&2
            return 1
            ;;
    esac
}

setup_portable_main() {
    [[ "$#" -eq 0 ]] || {
        echo "Usage: $(basename "$0")" >&2
        return 2
    }

    cd "$ROOT_DIR"
    install_portable_tools
    verify_portable_tools
}

if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
    setup_portable_main "$@"
fi
